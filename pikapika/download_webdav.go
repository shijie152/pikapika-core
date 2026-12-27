package pikapika

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/studio-b12/gowebdav"
	"gorm.io/gorm"
	cc "pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/properties"
)

func configuredShelf(option string) *davBookRequest {
	v, err := properties.LoadProperties(map[string]string{"webdavRoot": "", "webdavUsername": "", "webdavPassword": "", option: "true"})
	if err != nil || v[option] != "true" || v["webdavRoot"] == "" || v["webdavRoot"] == "https://your.dav.host/folder" {
		return nil
	}
	return &davBookRequest{Root: v["webdavRoot"], Username: v["webdavUsername"], Password: v["webdavPassword"]}
}

// Match by stable comic ID, even after a title change. An unreachable NAS
// must not block the normal download queue for the full transfer timeout.
func (p davBookRequest) lookup(id string) (*gowebdav.Client, string, error) {
	client, err := newDAVClient(p.Root, p.Username, p.Password)
	if err != nil {
		return nil, "", err
	}
	client.SetTimeout(5 * time.Second)
	files, err := client.ReadDir(bookShelf)
	if err != nil && !gowebdav.IsErrNotFound(err) {
		return nil, "", err
	}
	for _, f := range files {
		if b, ok := parseBook(f.Name(), f.Size()); ok && !f.IsDir() && b.ID == id {
			return client, b.File, nil
		}
	}
	return client, "", nil
}

type queuedDAVBook struct {
	worker  *downloadWorker
	pending map[string]*cc.ComicDownloadEp
}

type davQueueReader struct {
	io.Reader
	worker *downloadWorker
	idle   *time.Timer
}

func (r davQueueReader) Read(buf []byte) (int, error) {
	if r.worker.stopped() {
		return 0, errors.New("download stopped")
	}
	n, err := r.Reader.Read(buf)
	if n > 0 {
		r.idle.Reset(30 * time.Second)
	}
	return n, err
}

func (w *downloadWorker) tryDAVBook(eps []cc.ComicDownloadEp) {
	id := w.comic.ID
	if !safeBookID.MatchString(id) {
		return
	}
	target := queuedDAVBook{w, make(map[string]*cc.ComicDownloadEp)}
	for i := range eps {
		ep := &eps[i]
		if !ep.DownloadFinished && !ep.DownloadFailed && !ep.FetchedPictures && ep.DownloadPictureCount == 0 {
			target.pending[ep.ID] = ep
		}
	}
	if len(target.pending) == 0 {
		return
	}
	p := configuredShelf("webdavPreferBooks")
	if p == nil {
		return
	}
	client, file, err := p.lookup(id)
	if err != nil || file == "" || w.stopped() {
		return
	}
	dir, err := os.MkdirTemp(downloadDir, ".webdav-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	client.SetTimeout(time.Hour)
	stream, err := client.ReadStream(bookShelf + file)
	if err != nil {
		return
	}
	defer stream.Close()
	// Allow long book transfers, but fall back if the NAS stops sending data.
	idle := time.AfterFunc(30*time.Second, func() { stream.Close() })
	defer idle.Stop()
	if err = saveBookFile(filepath.Join(dir, "book.pki"), davQueueReader{stream, w, idle}, 8<<30); err != nil {
		return
	}
	idle.Stop()
	if err = importDAVBook(dir, id, &target); err != nil {
		fmt.Println("WebDAV book unavailable; continuing with original source")
	}
}

// Never replace an existing chapter or the local book, folder or queue state.
// Roll back directory moves if any SQL operation or the commit fails.
func (q *queuedDAVBook) commit(stage string, eps []cc.ComicDownloadEp, pages []cc.ComicDownloadPicture, b *JsonComicDownload) error {
	if len(eps) == 0 {
		return nil
	}
	w := q.worker
	id := w.comic.ID
	dest := downloadPath(id)
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	if w.stopped() {
		return errors.New("download stopped")
	}
	var moved []string
	move := func(name string) error {
		path := filepath.Join(dest, name)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("download already exists")
		}
		if err := os.Rename(filepath.Join(stage, name), path); err != nil {
			return err
		}
		moved = append(moved, name)
		return nil
	}
	useLogo := false
	err := func() error {
		deleteMu.Lock()
		defer deleteMu.Unlock()
		err := cc.Transaction(func(tx *gorm.DB) error {
			writer := tx.Session(&gorm.Session{SkipDefaultTransaction: true})
			for i := range pages {
				if err := writer.Create(&pages[i]).Error; err != nil {
					return err
				}
			}
			for _, ep := range eps {
				r := writer.Model(&cc.ComicDownloadEp{}).Where("comic_id = ? AND id = ? AND ep_order = ? AND fetched_pictures = 0 AND download_finished = 0", id, ep.ID, ep.EpOrder).Updates(map[string]any{
					"fetched_pictures": true, "download_finished": true, "download_finished_time": time.Now(), "selected_picture_count": ep.SelectedPictureCount, "download_picture_count": ep.SelectedPictureCount,
				})
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected != 1 {
					return errors.New("chapter changed")
				}
				if err := move(fmt.Sprint(ep.EpOrder)); err != nil {
					return err
				}
			}
			updates := map[string]any{
				"download_ep_count":      gorm.Expr("download_ep_count + ?", len(eps)),
				"selected_picture_count": gorm.Expr("selected_picture_count + ?", len(pages)),
				"download_picture_count": gorm.Expr("download_picture_count + ?", len(pages)),
			}
			if b.ThumbLocalPath != "" && w.comic.ThumbLocalPath == "" && move("logo") == nil {
				useLogo = true
				updates["thumb_local_path"] = b.ThumbLocalPath
				updates["thumb_file_size"] = b.ThumbFileSize
				updates["thumb_format"] = b.ThumbFormat
				updates["thumb_width"] = b.ThumbWidth
				updates["thumb_height"] = b.ThumbHeight
			}
			r := writer.Model(&cc.ComicDownload{}).Where("id = ? AND deleting = 0", id).Updates(updates)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return errors.New("book changed")
			}
			return nil
		})
		if err != nil {
			for _, name := range moved {
				os.Rename(filepath.Join(dest, name), filepath.Join(stage, name))
			}
		}
		return err
	}()
	if err != nil {
		return err
	}
	for _, ep := range eps {
		local := q.pending[ep.ID]
		local.DownloadFinished = true
		local.FetchedPictures = true
		local.SelectedPictureCount = ep.SelectedPictureCount
		local.DownloadPictureCount = ep.SelectedPictureCount
	}
	if useLogo {
		w.comic.ThumbLocalPath = b.ThumbLocalPath
	}
	w.comic.DownloadEpCount += int32(len(eps))
	w.comic.SelectedPictureCount += int32(len(pages))
	w.comic.DownloadPictureCount += int32(len(pages))
	downloadComicEventSend(w.comic)
	if exportDestination() != "" {
		for i := range pages {
			pic := &pages[i]
			data, err := os.ReadFile(downloadPath(pic.LocalPath))
			if err != nil {
				continue
			}
			if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
				downloadAndExport(w.comic, q.pending[pic.EpId], pic, data, format)
			}
		}
	}
	return nil
}

// Serialize compression and upload independently of the download workers.
var davUploadMu sync.Mutex

func scheduleDAVUpload(id string) {
	cfg := configuredShelf("webdavAutoUploadBooks")
	if cfg == nil {
		return
	}
	go uploadToShelf(id, *cfg)
}

func uploadToShelf(id string, cfg davBookRequest) {
	davUploadMu.Lock()
	defer davUploadMu.Unlock()
	current := configuredShelf("webdavAutoUploadBooks")
	if current == nil || *current != cfg {
		return
	}
	_, file, err := cfg.lookup(id)
	if file != "" {
		return
	}
	if err == nil {
		cfg.Action = "upload"
		cfg.ID = id
		_, err = cfg.execute()
	}
	if err != nil {
		fmt.Println("WebDAV auto-upload failed; local download retained")
	}
}
