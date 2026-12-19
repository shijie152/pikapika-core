package pikapika

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cc "pikapika/pikapika/database/comic_center"
)

func TestDownloadStartsBeforeLaterEpisodeLookups(t *testing.T) {
	setupBackendContract(t)
	oldRunning, oldThreads := downloadRunning, downloadThreadCount
	defer func() { downloadRunning, downloadThreadCount = oldRunning, oldThreads }()
	downloadRunning, downloadThreadCount = true, 1
	var mu sync.Mutex
	var calls []string
	failOnce := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/static/") {
			calls = append(calls, "image-"+strings.TrimPrefix(r.URL.Path, "/static/"))
			w.Write(contractPNG())
			return
		}
		var order int
		if _, err := fmt.Sscanf(r.URL.Path, "/comics/serial/order/%d/pages", &order); err != nil {
			t.Error(r.URL.Path)
			w.WriteHeader(404)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		id := fmt.Sprintf("%d-%d", order, page)
		calls = append(calls, "page-"+id)
		if id == "1-2" && failOnce {
			failOnce = false
			w.WriteHeader(503)
			return
		}
		pages := 1
		if order == 1 {
			pages = 2
		}
		doc := map[string]any{"_id": id, "media": map[string]string{"path": id}}
		msg := map[string]any{"pages": map[string]any{"page": page, "pages": pages, "docs": []any{doc}}}
		body, _ := json.Marshal(msg)
		fmt.Fprint(w, contractPicaResponse(string(body)))
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.Client.Transport = &picaMockTransport{target: target, server: server}
	c := &cc.ComicDownload{}
	c.ID = "serial"
	eps := []cc.ComicDownloadEp{{ID: "a", ComicId: c.ID, EpOrder: 2}, {ID: "b", ComicId: c.ID, EpOrder: 1}}
	if err := cc.CreateDownload(c, &eps); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(c.ID), 0700); err != nil {
		t.Fatal(err)
	}
	w := downloadWorker{comic: c}
	w.initComic()
	mu.Lock()
	defer mu.Unlock()
	want := []string{"page-1-1", "page-1-2", "page-1-2", "image-1-1", "image-1-2", "page-2-1", "image-2-1"}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("requests = %v, want %v", calls, want)
	}
	got, err := cc.FindComicDownloadById(c.ID)
	if err != nil || got == nil || !got.DownloadFinished || got.DownloadEpCount != 2 || got.DownloadPictureCount != 3 || got.SelectedPictureCount != 3 {
		t.Fatalf("final state = %+v, %v", got, err)
	}
}

func TestDownloadRetrySkipsFinishedEpisodes(t *testing.T) {
	setupBackendContract(t)
	oldRunning := downloadRunning
	defer func() { downloadRunning = oldRunning }()
	downloadRunning = true
	imageSwitchAddress = 0
	var mu sync.Mutex
	hits := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hits[r.URL.Path]++
		if r.URL.Path == "/static/1" && hits[r.URL.Path] == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(contractPNG())
	}))
	defer server.Close()
	imageHttpClient = server.Client()
	c := &cc.ComicDownload{}
	c.ID = "retry"
	eps := []cc.ComicDownloadEp{{ID: "first", ComicId: c.ID, EpOrder: 1}, {ID: "second", ComicId: c.ID, EpOrder: 2}}
	if err := cc.CreateDownload(c, &eps); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(c.ID), 0700); err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		id := fmt.Sprint(ep.EpOrder)
		if err := cc.FetchPictures(c.ID, ep.ID, &[]cc.ComicDownloadPicture{{ID: id, ComicId: c.ID, EpId: ep.ID, EpOrder: ep.EpOrder, FileServer: server.URL, Path: id}}); err != nil {
			t.Fatal(err)
		}
	}
	for round := 1; round <= 2; round++ {
		if round == 2 {
			if err := cc.ResetAll(); err != nil {
				t.Fatal(err)
			}
		}
		book, err := cc.FindComicDownloadById(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		w := downloadWorker{comic: book}
		w.initComic()
		got, err := cc.FindComicDownloadById(c.ID)
		if err != nil || got == nil || got.DownloadFailed != (round == 1) || got.DownloadFinished != (round == 2) || got.DownloadEpCount != int32(round) || got.DownloadPictureCount != int32(round) || got.SelectedPictureCount != 2 {
			t.Fatalf("round %d result: %+v, %v", round, got, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["/static/1"] != 2 || hits["/static/2"] != 1 {
		t.Errorf("requests = %v", hits)
	}
}

func TestDownloadLooksAheadOnlyOneEpisode(t *testing.T) {
	t.Run("finish", func(t *testing.T) { testLookAhead(t, false) })
	t.Run("pause and resume", func(t *testing.T) { testLookAhead(t, true) })
}

func testLookAhead(t *testing.T, pause bool) {
	setupBackendContract(t)
	oldRunning, oldThreads := downloadRunning, downloadThreadCount
	defer func() { downloadRunning, downloadThreadCount = oldRunning, oldThreads }()
	downloadRunning, downloadThreadCount = true, 2
	release := make(chan struct{})
	image := make(chan struct{}, 1)
	lookups := make(chan int, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") {
			if r.URL.Path == "/static/1" {
				image <- struct{}{}
				<-release
			}
			w.Write(contractPNG())
			return
		}
		var order int
		if _, err := fmt.Sscanf(r.URL.Path, "/comics/lookahead/order/%d/pages", &order); err != nil {
			t.Error(r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		lookups <- order
		id := strconv.Itoa(order)
		doc := map[string]any{"_id": id, "media": map[string]string{"path": id}}
		msg := map[string]any{"pages": map[string]any{"page": 1, "pages": 1, "docs": []any{doc}}}
		body, _ := json.Marshal(msg)
		fmt.Fprint(w, contractPicaResponse(string(body)))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client.Client.Transport = &picaMockTransport{target: u, server: srv}
	c := &cc.ComicDownload{}
	c.ID = "lookahead"
	var eps []cc.ComicDownloadEp
	for i := 1; i <= 3; i++ {
		eps = append(eps, cc.ComicDownloadEp{ID: strconv.Itoa(i), ComicId: c.ID, EpOrder: int32(i)})
	}
	if err := cc.CreateDownload(c, &eps); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(c.ID), 0700); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&downloadWorker{comic: c}).initComic()
	}()
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer func() { unblock(); <-done }()
	select {
	case <-image:
	case <-time.After(time.Second):
		t.Fatal("first image never started")
	}
	for i := 1; i <= 2; i++ {
		select {
		case got := <-lookups:
			if got != i {
				t.Fatalf("episode %d, want %d", got, i)
			}
		case <-time.After(time.Second):
			t.Fatalf("episode %d waited for the first image", i)
		}
	}
	select {
	case n := <-lookups:
		t.Fatalf("early lookup for episode %d", n)
	case <-time.After(30 * time.Millisecond):
	}
	if pause {
		setDownloadRunning(false)
	}
	unblock()
	<-done
	if pause {
		got, err := cc.FindComicDownloadById(c.ID)
		if err != nil || got == nil || got.DownloadFailed || got.DownloadFinished || got.SelectedPictureCount != 2 || got.DownloadPictureCount != 1 {
			t.Fatalf("incorrect pause state: %+v, %v", got, err)
		}
		setDownloadRunning(true)
		(&downloadWorker{comic: got}).initComic()
	}
	if len(lookups) != 1 || <-lookups != 3 {
		t.Fatal("missing or duplicate episode request")
	}
	got, err := cc.FindComicDownloadById("lookahead")
	if err != nil || got == nil || !got.DownloadFinished || got.DownloadEpCount != 3 || got.DownloadPictureCount != 3 || got.SelectedPictureCount != 3 {
		t.Fatalf("incorrect progress: %+v, %v", got, err)
	}
}

func TestDownloadFailedPrefetchOnlyRetriesTheFailedEpisode(t *testing.T) {
	setupBackendContract(t)
	oldRunning, oldThreads := downloadRunning, downloadThreadCount
	defer func() { downloadRunning, downloadThreadCount = oldRunning, oldThreads }()
	downloadRunning, downloadThreadCount = true, 2
	var mu sync.Mutex
	var first, second int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/static/") {
			w.Write(contractPNG())
			return
		}
		id := "first"
		if strings.HasSuffix(r.URL.Path, "/order/2/pages") {
			second++
			if second <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			id = "second"
		} else {
			first++
		}
		doc := map[string]any{"_id": id, "media": map[string]string{"path": id}}
		msg := map[string]any{"pages": map[string]any{"page": 1, "pages": 1, "docs": []any{doc}}}
		body, _ := json.Marshal(msg)
		fmt.Fprint(w, contractPicaResponse(string(body)))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client.Client.Transport = &picaMockTransport{target: u, server: srv}
	c := &cc.ComicDownload{}
	c.ID = "partial"
	eps := []cc.ComicDownloadEp{{ID: "1", ComicId: c.ID, EpOrder: 1}, {ID: "2", ComicId: c.ID, EpOrder: 2}}
	if err := cc.CreateDownload(c, &eps); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath(c.ID), 0700); err != nil {
		t.Fatal(err)
	}
	(&downloadWorker{comic: c}).initComic()
	got, err := cc.FindComicDownloadById(c.ID)
	if err != nil || got == nil || !got.DownloadFailed || got.DownloadEpCount != 1 || got.DownloadPictureCount != 1 {
		t.Fatalf("unexpected partial result: %+v, %v", got, err)
	}
	if err := cc.ResetAll(); err != nil {
		t.Fatal(err)
	}
	(&downloadWorker{comic: got}).initComic()
	got, err = cc.FindComicDownloadById(c.ID)
	if err != nil || got == nil || !got.DownloadFinished || got.DownloadEpCount != 2 || got.DownloadPictureCount != 2 || got.SelectedPictureCount != 2 {
		t.Fatalf("unexpected retry result: %+v, %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if first != 1 || second != 3 {
		t.Errorf("episode requests = %d, %d", first, second)
	}
}
