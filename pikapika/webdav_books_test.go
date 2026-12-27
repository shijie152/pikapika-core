package pikapika

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"pikapika/pikapika/database/comic_center"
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
