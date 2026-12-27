package pikapika

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"pikapika/pikapika/database/comic_center"
	"strings"
	"sync"
	"testing"
)

func TestWebDAVBookRoundTrip(t *testing.T) {
	setupBackendContract(t)
	seedCompletedBackendDownload(t, "one")
	var mu sync.Mutex
	var archive []byte
	name := bookName("one", "完成漫画")
	path := "/share/pk.books/" + name
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(405)
		case "PROPFIND":
			if len(archive) == 0 {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(207)
			fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>/share/pk.books/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response><response><href>%s</href><propstat><prop><getcontentlength>%d</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, path, len(archive))
		case "PUT":
			if r.URL.Path != path || r.Header.Get("If-None-Match") != "*" || r.ContentLength <= 0 {
				t.Errorf("invalid upload %s", r.URL.Path)
			}
			if archive != nil {
				w.WriteHeader(412)
				return
			}
			archive, _ = io.ReadAll(r.Body)
			w.WriteHeader(201)
		case "GET":
			if r.URL.Path != path {
				t.Error("unexpected book")
			}
			w.Write(archive)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	run := func(action, id, file string) (string, error) {
		return FlatInvoke("webDAVBooks", fmt.Sprintf(`{"root":"%s/share","action":%q,"id":%q,"file":%q}`, server.URL, action, id, file))
	}
	if got, err := run("list", "", ""); err != nil || got != "[]" {
		t.Fatal(got, err)
	}
	if _, err := run("upload", "one", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := run("upload", "one", ""); err == nil {
		t.Fatal("duplicate remote upload")
	}
	got, err := run("list", "", "")
	var books []davBook
	if err != nil || json.Unmarshal([]byte(got), &books) != nil || len(books) != 1 || books[0].Title != "完成漫画" || books[0].Size <= 0 {
		t.Fatal(got, err)
	}
	if _, err := run("download", "one", name); err == nil {
		t.Fatal("overwrote existing download")
	}
	if err := comic_center.TrueDelete("one"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(downloadPath("one")); err != nil {
		t.Fatal(err)
	}
	if _, err := run("download", "../one", name); err == nil {
		t.Fatal("accepted unsafe ID")
	}
	if _, err := run("download", "one", "../"+name); err == nil {
		t.Fatal("accepted unsafe filename")
	}
	mu.Lock()
	valid := archive
	archive = []byte("broken")
	mu.Unlock()
	if _, err := run("download", "one", name); err == nil {
		t.Fatal("accepted broken archive")
	}
	mu.Lock()
	archive = valid
	mu.Unlock()
	if _, err := run("download", "one", name); err != nil {
		t.Fatal(err)
	}
	pics, err := comic_center.ListDownloadPictureByEpId("one-ep")
	if err != nil || len(pics) != 1 {
		t.Fatal(err, pics)
	}
	for _, path := range []string{pics[0].LocalPath, "one/logo"} {
		data, err := os.ReadFile(downloadPath(path))
		if err != nil || !bytes.Equal(data, contractPNG()) {
			t.Fatal(path, err)
		}
	}
	if files, _ := filepath.Glob(downloadPath(".webdav-*")); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestWebDAVBookBatchImport(t *testing.T) {
	t.Run("complete", func(t *testing.T) { testBookBatch(t, false) })
	t.Run("last page conflict rolls back", func(t *testing.T) { testBookBatch(t, true) })
}

func testBookBatch(t *testing.T, conflict bool) {
	setupBackendContract(t)
	seedCompletedBackendDownload(t, "existing")
	dir := t.TempDir()
	// Android apps may have no writable system temp directory for SQLite.
	t.Setenv("TMPDIR", "/")
	t.Setenv("SQLITE_TMPDIR", "/")
	const id = "0123456789abcdef01234567"
	// Realistic indexed paths and IDs force the old multi-row statements
	// to exceed SQLite's in-memory statement journal on Android.
	const count = 241
	var b JsonComicDownload
	b.ID = id
	b.DownloadFinished = true
	var ep JsonComicDownloadEp
	ep.ID = "0123456789abcdef01234568"
	ep.ComicId = id
	ep.EpOrder = 1
	ep.DownloadFinished = true
	for i := 1; i <= count; i++ {
		ep.PictureList = append(ep.PictureList, JsonComicDownloadPicture{ComicDownloadPicture: comic_center.ComicDownloadPicture{
			OriginalName: fmt.Sprintf("%036d.jpg", i), FileServer: "https://images.example.invalid",
			Path: fmt.Sprintf("images/%032x/%036d.jpg", i*7919, i), FileSize: 900000, Format: "jpeg", Width: 2125, Height: 3000,
			ID: fmt.Sprintf("%024x", i), ComicId: id, EpId: ep.ID, EpOrder: 1, RankInEp: int32(i), DownloadFinished: true,
		}})
	}
	if conflict {
		ep.PictureList[count-1].ID = "existing-pic"
	}
	b.EpList = []JsonComicDownloadEp{ep}
	file, err := os.Create(filepath.Join(dir, "book.pki"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	add := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal([]JsonComicDownload{b})
	if err != nil {
		t.Fatal(err)
	}
	add("data.js", data)
	for i := 1; i <= count; i++ {
		add(fmt.Sprintf("%s/pictures/0001_%04d", id, i), contractPNG())
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	err = installDAVBook(dir, id)
	if conflict {
		if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed") {
			t.Fatalf("expected duplicate page error, got %v", err)
		}
		if comic, err := comic_center.FindComicDownloadById(id); err != nil || comic != nil {
			t.Fatalf("partial book: %v %v", comic, err)
		}
		if episodes, err := comic_center.ListDownloadEpByComicId(id); err != nil || len(episodes) != 0 {
			t.Fatalf("partial chapters: %d %v", len(episodes), err)
		}
		if pages, err := comic_center.ListDownloadPictureByEpId(ep.ID); err != nil || len(pages) != 0 {
			t.Fatalf("partial pages: %d %v", len(pages), err)
		}
		if _, err := os.Stat(downloadPath(id)); !os.IsNotExist(err) {
			t.Fatal("published incomplete book")
		}
		if pages, err := comic_center.ListDownloadPictureByEpId("existing-ep"); err != nil || len(pages) != 1 {
			t.Fatal("changed existing book")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	pics, err := comic_center.ListDownloadPictureByEpId(ep.ID)
	if err != nil || len(pics) != count {
		t.Fatalf("pages=%d err=%v", len(pics), err)
	}
}
