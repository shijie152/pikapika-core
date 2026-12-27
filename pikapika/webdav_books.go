package pikapika

import (
	"archive/zip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-b12/gowebdav"
	"gorm.io/gorm"
	"pikapika/pikapika/database/comic_center"
)

const bookShelf = "/pk.books/"

var safeBookID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

type davBook struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Size  int64  `json:"size"`
	File  string `json:"file"`
}

// Keep the catalog in the directory listing. No shared manifest to overwrite.
func bookName(id, title string) string {
	for len(title) > 105 {
		_, n := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-n]
	}
	return id + "." + base64.RawURLEncoding.EncodeToString([]byte(title)) + ".pki"
}

func parseBook(name string, size int64) (davBook, bool) {
	stem, ok := strings.CutSuffix(name, ".pki")
	id, encoded, sep := strings.Cut(stem, ".")
	if !ok || !sep || !safeBookID.MatchString(id) || len(encoded) > 140 {
		return davBook{}, false
	}
	title, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !utf8.Valid(title) || bookName(id, string(title)) != name {
		return davBook{}, false
	}
	return davBook{id, string(title), size, name}, true
}

type davBookRequest struct{ Root, Username, Password, Action, ID, File string }

func webDAVBooks(params string) (string, error) {
	var p davBookRequest
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return "", err
	}
	return p.execute()
}

func (p davBookRequest) execute() (string, error) {
	client, err := newDAVClient(p.Root, p.Username, p.Password)
	if err != nil {
		return "", err
	}
	if p.Action == "list" {
		files, err := client.ReadDir(bookShelf)
		if err != nil && !gowebdav.IsErrNotFound(err) {
			return "", err
		}
		books := []davBook{}
		for _, f := range files {
			if b, ok := parseBook(f.Name(), f.Size()); ok && !f.IsDir() {
				books = append(books, b)
			}
		}
		data, err := json.Marshal(books)
		return string(data), err
	}
	if !safeBookID.MatchString(p.ID) {
		return "", errors.New("invalid book ID")
	}
	comic, err := comic_center.FindComicDownloadById(p.ID)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(downloadDir, 0700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(downloadDir, ".webdav-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	archive := filepath.Join(dir, "book.pki")
	client.SetTimeout(60 * time.Minute)
	switch p.Action {
	case "upload":
		if comic == nil || !comic.DownloadFinished || comic.Deleting {
			return "", errors.New("download not ready")
		}
		if err = writePkiArchive([]string{p.ID}, dir, "book.pki"); err != nil {
			return "", err
		}
		file, err := os.Open(archive)
		if err != nil {
			return "", err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return "", err
		}
		if info.Size() > 8<<30 {
			return "", errors.New("book exceeds 8 GiB")
		}
		if _, err = zip.NewReader(file, info.Size()); err != nil {
			return "", err
		}
		// WriteStream creates its parent automatically; initialize a missing root first.
		if err = client.Mkdir(bookShelf, 0755); gowebdav.IsErrCode(err, 409) || gowebdav.IsErrNotFound(err) {
			err = client.Mkdir("/", 0755)
		}
		if err != nil {
			return "", err
		}
		client.SetInterceptor(func(method string, req *http.Request) {
			if method == http.MethodPut {
				req.ContentLength = info.Size()
				req.Header.Set("If-None-Match", "*")
			}
		})
		return "", client.WriteStream(bookShelf+bookName(p.ID, comic.Title), file, 0600)
	case "download":
		b, ok := parseBook(p.File, 0)
		if !ok || b.ID != p.ID || comic != nil {
			return "", errors.New("invalid or existing book")
		}
		stream, err := client.ReadStream(bookShelf + b.File)
		if err != nil {
			return "", err
		}
		defer stream.Close()
		if err = saveBookFile(archive, stream, 8<<30); err != nil {
			return "", err
		}
		return "", installDAVBook(dir, p.ID)
	default:
		return "", errors.New("invalid book action")
	}
}

func saveBookFile(name string, r io.Reader, limit int64) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if n > limit || n == 0 {
		return errors.New("invalid book file size")
	}
	return closeErr
}

// Cloud archives are untrusted. Reconstruct paths from numeric positions, stage
// files first, then insert (never replace) records and publish the directory.
func installDAVBook(dir, id string) error {
	return importDAVBook(dir, id, nil)
}

// A queue import fills only untouched chapters selected on this device.
func importDAVBook(dir, id string, target *queuedDAVBook) error {
	z, err := zip.OpenReader(filepath.Join(dir, "book.pki"))
	if err != nil {
		return err
	}
	defer z.Close()
	meta, err := z.Open("data.js")
	if err != nil {
		return err
	}
	defer meta.Close()
	data, err := io.ReadAll(io.LimitReader(meta, 32<<20))
	if err != nil {
		return err
	}
	var books []JsonComicDownload
	if json.Unmarshal([]byte(strings.TrimPrefix(string(data), "data = ")), &books) != nil || len(books) != 1 {
		return errors.New("invalid book metadata")
	}
	b := &books[0]
	if !safeBookID.MatchString(id) || b.ID != id || !b.DownloadFinished || b.Deleting || len(b.EpList) == 0 {
		return errors.New("invalid book")
	}
	stage := filepath.Join(dir, "pages")
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	var remaining int64 = 8 << 30
	extract := func(src, dst string) error {
		f, err := z.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > remaining || info.Size() > 128<<20 {
			return errors.New("invalid page size")
		}
		remaining -= info.Size()
		return saveBookFile(filepath.Join(stage, dst), f, info.Size())
	}
	b.ThumbLocalPath = ""
	if err = extract(id+"/logo", "logo"); err == nil {
		b.ThumbLocalPath = id + "/logo"
	} else if !os.IsNotExist(err) {
		return err
	}
	var episodes []comic_center.ComicDownloadEp
	var pages []comic_center.ComicDownloadPicture
	for _, ep := range b.EpList {
		if target != nil {
			local := target.pending[ep.ID]
			if local == nil || local.EpOrder != ep.EpOrder {
				continue
			}
			if target.worker.stopped() {
				return errors.New("download stopped")
			}
		}
		if ep.ComicId != id || ep.ID == "" || !ep.DownloadFinished || len(ep.PictureList) == 0 {
			return errors.New("invalid chapter")
		}
		folder := fmt.Sprint(ep.EpOrder)
		if err = os.Mkdir(filepath.Join(stage, folder), 0700); err != nil {
			return err
		}
		ep.SelectedPictureCount = int32(len(ep.PictureList))
		ep.DownloadPictureCount = ep.SelectedPictureCount
		episodes = append(episodes, ep.ComicDownloadEp)
		for i, pic := range ep.PictureList {
			if target != nil && (pic.RankInEp != int32(i+1) || pic.DownloadFailed || target.worker.stopped()) {
				return errors.New("invalid or interrupted chapter")
			}
			if pic.ID == "" || pic.ComicId != id || pic.EpId != ep.ID || pic.EpOrder != ep.EpOrder || !pic.DownloadFinished {
				return errors.New("invalid page")
			}
			rel := fmt.Sprintf("%s/%d", folder, pic.RankInEp)
			if err = extract(fmt.Sprintf("%s/pictures/%04d_%04d", id, ep.EpOrder, pic.RankInEp), rel); err != nil {
				return err
			}
			pic.LocalPath = id + "/" + rel
			pages = append(pages, pic.ComicDownloadPicture)
		}
	}
	if target != nil {
		return target.commit(stage, episodes, pages, b)
	}
	dest := downloadPath(id)
	published := false
	err = comic_center.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&b.ComicDownload).Error; err != nil {
			return err
		}
		// A multi-row INSERT can spill SQLite's statement journal to a
		// read-only Android temp directory even without nested savepoints.
		// Single-row statements share the outer transaction and its rollback.
		writer := tx.Session(&gorm.Session{SkipDefaultTransaction: true})
		for i := range episodes {
			if err := writer.Create(&episodes[i]).Error; err != nil {
				return err
			}
		}
		for i := range pages {
			if err := writer.Create(&pages[i]).Error; err != nil {
				return err
			}
		}
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			return errors.New("download directory already exists")
		}
		if err := os.Rename(stage, dest); err != nil {
			return err
		}
		published = true
		return nil
	})
	if err != nil && published {
		os.Rename(dest, stage)
	}
	return err
}
