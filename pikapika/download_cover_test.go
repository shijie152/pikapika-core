package pikapika

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	cc "pikapika/pikapika/database/comic_center"
)

func TestSlowCoverDoesNotBlockDownload(t *testing.T) {
	setupBackendContract(t)
	export := t.TempDir()
	oldExport := downloadAndExportPath
	downloadAndExportPath = export
	t.Cleanup(func() { downloadAndExportPath = oldExport })
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	backend := contractServer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/static/cover.png" {
			close(entered)
			<-release
		}
		backend.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	client.Client.Transport = &picaMockTransport{target: u, server: srv}
	startTestQueue(t)
	defer unblock()
	done := make(chan error, 1)
	go func() { _, err := FlatInvoke("createDownload", coverFixture); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(700 * time.Millisecond):
		unblock()
		<-done
		t.Fatal("confirmation waited for the cover")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("missing cover request")
	}
	waitDownload(t, func() bool {
		c, _ := cc.FindComicDownloadById("c1")
		return c != nil && c.DownloadFinished && c.DownloadPictureCount == 1 && c.ThumbLocalPath == ""
	})
	unblock()
	waitDownload(t, func() bool {
		c, _ := cc.FindComicDownloadById("c1")
		if c == nil || c.ThumbLocalPath != "c1/logo" || c.ThumbWidth != 1 || c.ThumbHeight != 1 {
			return false
		}
		logo, err := os.ReadFile(downloadPath(c.ThumbLocalPath))
		copy, exportErr := os.ReadFile(filepath.Join(export, "Demo", "logo.png"))
		return err == nil && exportErr == nil && bytes.Equal(logo, contractPNG()) && bytes.Equal(copy, logo)
	})
}

const coverFixture = "{\"comic\":{\"id\":\"c1\",\"title\":\"Demo\",\"thumbPath\":\"cover.png\"},\"epList\":[{\"id\":\"ep1\",\"comicId\":\"c1\",\"epOrder\":1,\"title\":\"Ep\"}]}"

func TestCoverDeletedDuringTransfer(t *testing.T) {
	setupBackendContract(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.Write(contractPNG())
	}))
	t.Cleanup(srv.Close)
	imageSwitchAddress = 0
	imageHttpClient = srv.Client()
	book := &cc.ComicDownload{}
	book.ID, book.ThumbFileServer, book.ThumbPath = "delete-cover", srv.URL, "cover.png"
	if err := cc.CreateDownload(book, &[]cc.ComicDownloadEp{{ID: "ep", ComicId: book.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(book.ID), 0700); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- downloadCover(book.ID)
	}()
	defer func() { unblock(); <-done }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("missing cover request")
	}
	if err := deleteDownloadComic(book.ID); err != nil {
		t.Fatal(err)
	}
	if !downloadDelete() {
		t.Fatal("cover transfer blocked deletion")
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := cc.FindComicDownloadById(book.ID); got != nil || err != nil {
		t.Fatalf("deleted task returned: %+v %v", got, err)
	}
	if _, err := os.Stat(downloadPath(book.ID)); !os.IsNotExist(err) {
		t.Fatalf("cover directory returned: %v", err)
	}
}
