package pikapika

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	cc "pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/utils"
)

// downloadMu protects the cover queue. Only one cover uses an image slot at a time.
var pendingCovers = map[string]bool{}

func enqueueDownload(comic *cc.ComicDownload, episodes *[]cc.ComicDownloadEp) error {
	if !filepath.IsLocal(comic.ID) || filepath.Base(comic.ID) != comic.ID || comic.ID == "." {
		return errors.New("invalid comic ID")
	}
	downloadMu.Lock()
	defer downloadMu.Unlock()
	if err := os.MkdirAll(downloadPath(comic.ID), utils.CreateDirMode); err != nil {
		return err
	}
	if err := cc.CreateDownload(comic, episodes); err != nil {
		return err
	}
	if comic.ThumbPath != "" && comic.ThumbLocalPath == "" {
		pendingCovers[comic.ID] = true
	}
	notifyDownloadsLocked()
	return nil
}

func coverLoop(ctx context.Context) {
	// Resume covers for downloads that were interrupted on the previous run.
	books, _ := cc.AllNeedDownload()
	downloadMu.Lock()
	for _, c := range books {
		if c.ThumbPath != "" && c.ThumbLocalPath == "" {
			pendingCovers[c.ID] = true
		}
	}
	downloadMu.Unlock()
	for ctx.Err() == nil {
		downloadMu.Lock()
		changed := downloadChanged
		var id string
		for id = range pendingCovers {
			delete(pendingCovers, id)
			break
		}
		downloadMu.Unlock()
		if id != "" {
			if err := downloadCover(id); err != nil {
				fmt.Printf("download cover: %v\n", err)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

func downloadCover(id string) error {
	book, err := cc.FindComicDownloadById(id)
	if err != nil || book == nil || book.Deleting || book.ThumbLocalPath != "" || book.ThumbPath == "" {
		return err
	}
	buf, img, format, err := decodeFromCache(book.ThumbFileServer, book.ThumbPath)
	if err != nil {
		buf, img, format, err = decodeFromUrl(book.ThumbFileServer, book.ThumbPath)
		if err != nil {
			return err
		}
	}
	// Send the event after the file lock is free. The last page can finish first.
	var completed *cc.ComicDownload
	defer func() {
		if completed != nil {
			downloadEventChannelMutex.Lock()
			defer downloadEventChannelMutex.Unlock()
			downloadComicEventSend(completed)
		}
	}()
	deleteMu.Lock()
	defer deleteMu.Unlock()
	current, err := cc.FindComicDownloadById(id)
	if err != nil || current == nil || current.Deleting || current.ThumbLocalPath != "" ||
		current.ThumbFileServer != book.ThumbFileServer || current.ThumbPath != book.ThumbPath {
		return err
	}
	local := path.Join(id, "logo")
	if err := os.WriteFile(downloadPath(local), buf, utils.CreateFileMode); err != nil {
		return err
	}
	current.ThumbLocalPath, current.ThumbFileSize, current.ThumbFormat = local, int64(len(buf)), format
	current.ThumbWidth, current.ThumbHeight = int32(img.Bounds().Dx()), int32(img.Bounds().Dy())
	if err := cc.UpdateDownloadLogo(id, current.ThumbFileSize, format, current.ThumbWidth, current.ThumbHeight, local); err != nil {
		return err
	}
	if current.DownloadFinished {
		downloadAndExportLogo(current)
		completed = current
	}
	return nil
}

// The last of the cover and the pages triggers the export.
func finalizeDownload(id string) (*cc.ComicDownload, error) {
	deleteMu.Lock()
	defer deleteMu.Unlock()
	return cc.FinalizeDownload(id)
}
