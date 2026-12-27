package pikapika

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	cc "pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/properties"
)

func TestWebDAVBookQueue(t *testing.T) {
	setupBackendContract(t)
	old := downloadRunning
	downloadRunning = true
	defer func() { downloadRunning = old }()
	var mu sync.Mutex
	var archive []byte
	var puts, gets int
	var broken bool
	const id = "queue"
	cloud := "/share/pk.books/" + bookName(id, "完成漫画")
	uploaded := make(chan bool, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(405)
		case "PROPFIND":
			if archive == nil {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(207)
			fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>/share/pk.books/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response><response><href>%s</href><propstat><prop><getcontentlength>%d</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, cloud, len(archive))
		case "PUT":
			if r.URL.Path != cloud || r.Header.Get("If-None-Match") != "*" {
				t.Error("invalid automatic PUT")
			}
			puts++
			archive, _ = io.ReadAll(r.Body)
			w.WriteHeader(201)
			uploaded <- true
		case "GET":
			if r.URL.Path != cloud {
				t.Error("wrong cloud book")
			}
			gets++
			if broken {
				w.Write([]byte("bad zip"))
				return
			}
			w.Write(archive)
		default:
			t.Errorf("unexpected request: %s", r.Method)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	save := func(k, v string) {
		if err := properties.SaveProperty(k, v); err != nil {
			t.Fatal(err)
		}
	}
	save("webdavRoot", server.URL+"/share")
	c := seedCompletedBackendDownload(t, id)
	// A complete remote book contains a second chapter the device won't select.
	extra := []cc.ComicDownloadEp{{ID: "extra", ComicId: id, EpOrder: 2, Title: "extra"}}
	if err := cc.AddDownload(c, &extra); err != nil {
		t.Fatal(err)
	}
	if err := cc.FetchPictures(id, "extra", &[]cc.ComicDownloadPicture{{ID: "extra-page", ComicId: id, EpId: "extra", EpOrder: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(id+"/2"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(downloadPath(id+"/2/1"), contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cc.PictureSuccess(id, "extra", "extra-page", int64(len(contractPNG())), "png", 1, 1, id+"/2/1"); err != nil {
		t.Fatal(err)
	}
	if err := cc.EpSuccess(id, "extra"); err != nil {
		t.Fatal(err)
	}
	w := downloadWorker{comic: c}
	w.summaryDownload()
	select {
	case <-uploaded:
	case <-time.After(5 * time.Second):
		t.Fatal("missing automatic upload")
	}
	davUploadMu.Lock()
	davUploadMu.Unlock()
	uploadToShelf(id, *configuredShelf("webdavAutoUploadBooks"))
	save("webdavAutoUploadBooks", "false")
	if configuredShelf("webdavAutoUploadBooks") != nil {
		t.Fatal("upload switch ignored")
	}
	if err := cc.TrueDelete(id); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(downloadPath(id)); err != nil {
		t.Fatal(err)
	}
	book := &cc.ComicDownload{}
	book.ID = id
	book.CustomFolder = "keep"
	book.Title = "renamed"
	eps := []cc.ComicDownloadEp{{ID: id + "-ep", ComicId: id, EpOrder: 1}}
	if err := cc.CreateDownload(book, &eps); err != nil {
		t.Fatal(err)
	}
	w.comic = book
	save("webdavPreferBooks", "false")
	w.tryDAVBook(eps)
	save("webdavPreferBooks", "true")
	mu.Lock()
	broken = true
	mu.Unlock()
	w.tryDAVBook(eps)
	if eps[0].DownloadFinished || eps[0].FetchedPictures {
		t.Fatal("corrupt archive blocked source fallback")
	}
	mu.Lock()
	broken = false
	mu.Unlock()
	// A cloud hit must work without an API login.
	token := client.Token
	client.Token = ""
	defer func() { client.Token = token }()
	w.initComic()
	got, err := cc.FindComicDownloadById(id)
	if err != nil || got == nil || !got.DownloadFinished || got.DownloadEpCount != 1 || got.DownloadPictureCount != 1 || got.SelectedPictureCount != 1 || got.CustomFolder != "keep" || got.Title != "renamed" {
		t.Fatalf("cloud download: %+v %v", got, err)
	}
	if _, err := os.Stat(downloadPath(id + "/2")); !os.IsNotExist(err) {
		t.Fatal("unselected chapter imported")
	}
	if ep, err := cc.ListDownloadEpByComicId(id); err != nil || len(ep) != 1 {
		t.Fatal("unselected chapter changed the local queue")
	}
	data, err := os.ReadFile(downloadPath(id + "/1/1"))
	if err != nil || !bytes.Equal(data, contractPNG()) {
		t.Fatal("page not restored")
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 1 || gets != 2 {
		t.Fatalf("PUT=%d GET=%d", puts, gets)
	}
}
