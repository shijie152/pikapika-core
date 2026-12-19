package pikapika

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"pikapika/pikapika/database/comic_center"
)

func TestDownloadImageAttempts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status, want int
		recover      bool
	}{
		{"missing", http.StatusNotFound, 1, false},
		{"busy", http.StatusServiceUnavailable, 2, false},
		{"recovers", http.StatusBadGateway, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupBackendContract(t)
			imageSwitchAddress = 0
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 && tc.recover {
					w.Write(contractPNG())
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			imageHttpClient = server.Client()
			c := &comic_center.ComicDownload{}
			c.ID = "attempts"
			ep := comic_center.ComicDownloadEp{ID: "ep", ComicId: c.ID, EpOrder: 1}
			if err := comic_center.CreateDownload(c, &[]comic_center.ComicDownloadEp{ep}); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(downloadPath(c.ID), 0700); err != nil {
				t.Fatal(err)
			}
			pics := []comic_center.ComicDownloadPicture{{ID: "pic", ComicId: c.ID, EpId: ep.ID, EpOrder: 1, FileServer: server.URL, Path: "test.png"}}
			if err := comic_center.FetchPictures(c.ID, ep.ID, &pics); err != nil {
				t.Fatal(err)
			}
			w := downloadWorker{comic: c, ep: &ep}
			pics, err := comic_center.ListDownloadPictureByEpId(ep.ID)
			if err != nil || len(pics) != 1 {
				t.Fatalf("pictures: %v, %v", pics, err)
			}
			w.downloadPicture(&pics[0])
			if got := int(hits.Load()); got != tc.want {
				t.Errorf("got %d requests, want %d", got, tc.want)
			}
			got, err := comic_center.FindDownloadPictureByOrder(c.ID, 1, 1)
			if err != nil || got == nil || got.DownloadFinished != tc.recover || got.DownloadFailed == tc.recover {
				t.Fatalf("picture state: %+v %v", got, err)
			}
		})
	}
}

func TestMirrorFailureFallsBackOnce(t *testing.T) {
	setupBackendContract(t)
	imageSwitchAddress = 90
	var mirrorHits, originalHits atomic.Int32
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mirrorHits.Add(1); w.WriteHeader(404) }))
	defer mirror.Close()
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { originalHits.Add(1); fmt.Fprint(w, "image") }))
	defer original.Close()
	imageHttpClient = original.Client()
	imageSwitchAddresses[90] = mirror.URL
	defer delete(imageSwitchAddresses, 90)
	data, err := fetchImageBytes(original.URL, "cover.png")
	if err != nil || string(data) != "image" || mirrorHits.Load() != 1 || originalHits.Load() != 1 {
		t.Fatalf("mirror=%d original=%d body=%q err=%v", mirrorHits.Load(), originalHits.Load(), data, err)
	}
}

func TestImageIdleTimeout(t *testing.T) {
	for _, headers := range []bool{false, true} {
		t.Run(fmt.Sprintf("headers_%t", headers), func(t *testing.T) {
			closed := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(closed)
				if headers {
					w.Write([]byte("first"))
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
			}))
			defer srv.Close()
			_, err := fetchOnce(context.Background(), srv.Client(), srv.URL, "slow", 150*time.Millisecond)
			if !errors.Is(err, context.DeadlineExceeded) || canRetryImage(err) {
				t.Fatalf("timeout should release the slot without a retry: %v", err)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("request was not canceled")
			}
		})
	}
}

func TestImageIdleTimerResetsOnProgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 7; i++ {
			w.Write([]byte{'x'})
			w.(http.Flusher).Flush()
			time.Sleep(55 * time.Millisecond)
		}
	}))
	defer srv.Close()
	data, err := fetchOnce(context.Background(), srv.Client(), srv.URL, "image", 240*time.Millisecond)
	if err != nil || string(data) != "xxxxxxx" {
		t.Fatalf("active transfer stopped: %q, %v", data, err)
	}
}

func TestImageWaitForSlotHonorsDeadline(t *testing.T) {
	for i := 0; i < cap(imageSlots); i++ {
		imageSlots <- struct{}{}
		defer func() { <-imageSlots }()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := fetchOnce(ctx, nil, "", "", time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline while queued: %v", err)
	}
}

func TestImageDoesNotWaitBehindUnrelatedTransfer(t *testing.T) {
	setupBackendContract(t)
	imageSwitchAddress = 0
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/static/slow" {
			close(started)
			<-release
		}
		w.Write(contractPNG())
	}))
	defer srv.Close()
	imageHttpClient = srv.Client()
	done := make(chan error, 1)
	go func() { _, err := fetchImageBytes(srv.URL, "slow"); done <- err }()
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	<-started
	fast := make(chan error, 1)
	go func() {
		for i := 0; i < imageDownloadConcurrency; i++ {
			if _, err := fetchImageBytes(srv.URL, fmt.Sprint(i)); err != nil {
				fast <- err
				return
			}
		}
		fast <- nil
	}()
	select {
	case err := <-fast:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("fast images blocked by a slow request")
	}
}
