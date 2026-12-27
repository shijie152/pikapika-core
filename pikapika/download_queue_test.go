package pikapika

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	cc "pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/properties"
)

func startTestQueue(t *testing.T) {
	t.Helper()
	startTestQueueWithLimits(t, 2, 1)
}

func startTestQueueWithLimits(t *testing.T, images, books int) {
	t.Helper()
	running, threads, comics := downloadRunning, downloadThreadCount, downloadComicCount
	pending, index, claimed, paused, deleting := pendingComics, pendingIndex, claimedComics, awaitingLogin, deletingComics
	covers := pendingCovers
	pendingCovers = map[string]bool{}
	resetClaimState()
	awaitingLogin = map[string]bool{}
	deletingComics = map[string]bool{}
	downloadRunning, downloadThreadCount, downloadComicCount = true, images, books
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); downloadSupervisor(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		pendingCovers = covers
		downloadRunning, downloadThreadCount, downloadComicCount = running, threads, comics
		pendingComics, pendingIndex, claimedComics, awaitingLogin, deletingComics = pending, index, claimed, paused, deleting
	})
}

func waitDownload(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out before the 3-second poll")
}

func queueRequest(t *testing.T, method, id, ep string, order int32) {
	t.Helper()
	c := cc.ComicDownload{}
	c.ID = id
	c.Title = "Demo"
	c.ThumbPath = "cover.png"
	request, err := json.Marshal(map[string]any{"comic": c, "epList": []cc.ComicDownloadEp{{ID: ep, ComicId: id, EpOrder: order}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke(method, string(request)); err != nil {
		t.Fatal(err)
	}
}

func TestQueueWakesOnLoginAndResume(t *testing.T) {
	setupBackendContract(t)
	previous := client.Token
	client.Token = ""
	t.Cleanup(func() { client.Token = previous })
	startTestQueue(t)
	saveDownloadThreadCount(3)
	queueRequest(t, "createDownload", "c1", "ep-1", 1)
	waitDownload(t, func() bool {
		downloadMu.Lock()
		defer downloadMu.Unlock()
		return awaitingLogin["c1"]
	})
	book, err := cc.FindComicDownloadById("c1")
	if err != nil || book == nil || book.DownloadFailed {
		t.Fatalf("before login: %+v %v", book, err)
	}
	setDownloadRunning(false)
	setClientToken("contract-token")
	time.Sleep(40 * time.Millisecond)
	if got, _ := cc.FindComicDownloadById("c1"); got.DownloadFinished || got.DownloadFailed {
		t.Fatalf("paused task changed: %+v", got)
	}
	setDownloadRunning(true)
	waitDownload(t, func() bool {
		got, _ := cc.FindComicDownloadById("c1")
		return got != nil && got.DownloadFinished && got.DownloadPictureCount == 1
	})
}

func TestQueueDeleteWaitsForPendingWrite(t *testing.T) {
	setupBackendContract(t)
	imageSwitchAddress = 0
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.Write(contractPNG())
	}))
	t.Cleanup(server.Close)
	imageHttpClient = server.Client()
	book := &cc.ComicDownload{}
	book.ID = "delete"
	ep := cc.ComicDownloadEp{ID: "delete-ep", ComicId: book.ID, EpOrder: 1}
	if err := cc.CreateDownload(book, &[]cc.ComicDownloadEp{ep}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(book.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if err := cc.FetchPictures(book.ID, ep.ID, &[]cc.ComicDownloadPicture{{ID: "delete-pic", ComicId: book.ID, EpId: ep.ID, EpOrder: 1, FileServer: server.URL, Path: "data"}}); err != nil {
		t.Fatal(err)
	}
	startTestQueue(t)
	defer unblock()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("queue did not start")
	}
	saveDownloadComicCount(2)
	if err := deleteDownloadComic(book.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if got, _ := cc.FindComicDownloadById(book.ID); got == nil || !got.Deleting {
		t.Fatalf("directory removed during a write: %+v", got)
	}
	unblock()
	waitDownload(t, func() bool { got, _ := cc.FindComicDownloadById(book.ID); return got == nil })
	if _, err := os.Stat(downloadPath(book.ID)); !os.IsNotExist(err) {
		t.Errorf("download folder still present: %v", err)
	}
}

func TestQueueProcessesEpisodesAddedDuringDownload(t *testing.T) {
	setupBackendContract(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	backend := contractServer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/static/p.png":
			close(entered)
			<-release
		case "/comics/c1/order/2/pages":
			doc := map[string]any{"_id": "second", "media": map[string]string{"path": "cover.png"}}
			body, _ := json.Marshal(map[string]any{"pages": map[string]any{"docs": []any{doc}, "page": 1, "pages": 1}})
			w.Write([]byte(contractPicaResponse(string(body))))
			return
		}
		backend.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	client.Client.Transport = &picaMockTransport{target: u, server: srv}
	startTestQueue(t)
	defer unblock()
	queueRequest(t, "createDownload", "c1", "ep-1", 1)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first image never started")
	}
	queueRequest(t, "addDownload", "c1", "ep-2", 2)
	unblock()
	waitDownload(t, func() bool {
		got, _ := cc.FindComicDownloadById("c1")
		return got != nil && (got.DownloadFailed || got.DownloadFinished)
	})
	got, _ := cc.FindComicDownloadById("c1")
	if !got.DownloadFinished || got.DownloadFailed || got.SelectedEpCount != 2 || got.DownloadPictureCount != 2 {
		t.Fatalf("appended episode not processed: %+v", got)
	}
}

// Block each page until the test lets it finish. This verifies actual requests
// against the running queue, including a slot freed while another book is busy.
func TestQueueSpreadsConcurrencyAcrossComics(t *testing.T) {
	setupBackendContract(t)
	imageSwitchAddress = 0
	entered := make(chan string, 16)
	stop := make(chan struct{})
	gates := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/static/")
		entered <- id
		select {
		case <-gates[id[:1]]:
		case <-stop:
		}
		w.Write(contractPNG())
	}))
	t.Cleanup(server.Close)
	imageHttpClient = server.Client()
	for _, id := range []string{"a", "b", "c"} {
		book := &cc.ComicDownload{}
		book.ID = id
		ep := cc.ComicDownloadEp{ID: id + "-ep", ComicId: id, EpOrder: 1}
		if err := cc.CreateDownload(book, &[]cc.ComicDownloadEp{ep}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(downloadPath(id), 0700); err != nil {
			t.Fatal(err)
		}
		var pics []cc.ComicDownloadPicture
		for n := 1; n <= 2; n++ {
			key := fmt.Sprintf("%s%d", id, n)
			pics = append(pics, cc.ComicDownloadPicture{ID: key, ComicId: id, EpId: ep.ID, EpOrder: 1, FileServer: server.URL, Path: key})
		}
		if err := cc.FetchPictures(id, ep.ID, &pics); err != nil {
			t.Fatal(err)
		}
	}
	if err := properties.SaveProperty("downloadThreadCount", "4"); err != nil {
		t.Fatal(err)
	}
	if err := properties.SaveProperty("downloadComicCount", "2"); err != nil {
		t.Fatal(err)
	}
	oldInit, oldFlag, oldExport := initFlag, dlFlag, downloadAndExportPath
	oldRunning, oldThreads, oldComics := downloadRunning, downloadThreadCount, downloadComicCount
	t.Cleanup(func() {
		initFlag, dlFlag, downloadAndExportPath = oldInit, oldFlag, oldExport
		downloadRunning, downloadThreadCount, downloadComicCount = oldRunning, oldThreads, oldComics
	})
	initFlag, dlFlag = false, false
	InitPlugin(remoteDir, downloadDir, tmpDir)
	if downloadThreadCount != 1 || downloadComicCount != 2 {
		t.Fatalf("startup limits: %d per book, %d books", downloadThreadCount, downloadComicCount)
	}
	var activityMu sync.Mutex
	var lastEvent downloadActivity
	previousNotify := EventNotify
	SetEventNotify(func(message string) {
		var envelope struct{ Function, Content string }
		if json.Unmarshal([]byte(message), &envelope) != nil || envelope.Function != "DOWNLOAD_ACTIVE" {
			return
		}
		var state downloadActivity
		if err := json.Unmarshal([]byte(envelope.Content), &state); err != nil {
			t.Error(err)
			return
		}
		activityMu.Lock()
		defer activityMu.Unlock()
		if state.Revision > lastEvent.Revision {
			lastEvent = state
		}
	})
	t.Cleanup(func() { SetEventNotify(previousNotify) })
	startTestQueueWithLimits(t, downloadThreadCount, downloadComicCount)
	defer close(stop)
	next := func() string {
		t.Helper()
		select {
		case id := <-entered:
			return id
		case <-time.After(2 * time.Second):
			t.Fatal("missing image request")
			return ""
		}
	}
	var revision uint64
	checkActivity := func(ids string, running bool) {
		t.Helper()
		data, err := FlatInvoke("downloadActivity", "")
		var activity downloadActivity
		if err != nil || json.Unmarshal([]byte(data), &activity) != nil || activity.Revision <= revision || activity.Running != running || strings.Join(activity.IDs, ",") != ids {
			t.Fatalf("expected %q running=%v, got %s, %v", ids, running, data, err)
		}
		revision = activity.Revision
		waitDownload(t, func() bool {
			activityMu.Lock()
			defer activityMu.Unlock()
			return lastEvent.Revision != 0 && lastEvent.Running == running && strings.Join(lastEvent.IDs, ",") == ids
		})
	}
	first, second := next(), next()
	if !((first == "a1" && second == "b1") || (first == "b1" && second == "a1")) {
		t.Fatalf("first pair %s %s", first, second)
	}
	select {
	case id := <-entered:
		t.Fatalf("unexpected concurrent request: %s", id)
	case <-time.After(50 * time.Millisecond):
	}
	checkActivity("a,b", true)
	setDownloadRunning(false)
	checkActivity("", false)
	setDownloadRunning(true)
	checkActivity("a,b", true)
	close(gates["a"])
	for _, want := range []string{"a2", "c1"} {
		if got := next(); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	checkActivity("b,c", true)
	close(gates["b"])
	close(gates["c"])
	waitDownload(t, func() bool {
		for id := range gates {
			got, _ := cc.FindComicDownloadById(id)
			if got == nil || !got.DownloadFinished || got.DownloadPictureCount != 2 {
				return false
			}
		}
		return true
	})
	waitDownload(t, func() bool { return len(currentDownloadActivity().IDs) == 0 })
	checkActivity("", true)
}
