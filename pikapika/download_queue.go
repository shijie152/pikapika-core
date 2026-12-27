package pikapika

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	cc "pikapika/pikapika/database/comic_center"
)

const maxComicWorkers = 8
const downloadPollInterval = 3 * time.Second

// The same mutex protects the queue snapshot and its change notification.
// A worker subscribes before it checks the database to avoid lost wakeups.
var downloadMu sync.Mutex
var deleteMu sync.Mutex
var downloadChanged = make(chan struct{})
var downloadRunning bool
var downloadThreadCount = 1
var downloadComicCount = 1
var dlFlag = true
var pendingComics []cc.ComicDownload
var pendingIndex int
var claimedComics = map[string]bool{}
var awaitingLogin = map[string]bool{}
var deletingComics = map[string]bool{}

// Progress and cover events describe a single book. The queue alone knows
// which workers own books, including those waiting for their first response.
type downloadActivity struct {
	Revision uint64   `json:"revision"`
	Running  bool     `json:"running"`
	IDs      []string `json:"ids"`
}

var activityRevision uint64

func currentDownloadActivity() downloadActivity {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	// Events and the initial method response can reach the UI out of order.
	activityRevision++
	ids := make([]string, 0, len(claimedComics))
	if downloadRunning {
		for id := range claimedComics {
			if !deletingComics[id] && !awaitingLogin[id] {
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	return downloadActivity{Revision: activityRevision, Running: downloadRunning, IDs: ids}
}

func sendDownloadActivity() {
	if payload, err := serialize(currentDownloadActivity(), nil); err == nil {
		onEvent("DOWNLOAD_ACTIVE", payload)
	}
}

type downloadWorker struct {
	slot       int
	comic      *cc.ComicDownload
	ep         *cc.ComicDownloadEp
	needsLogin bool
}

func notifyDownloadsLocked() {
	pendingComics = nil
	pendingIndex = 0
	close(downloadChanged)
	downloadChanged = make(chan struct{})
}

func notifyDownloads() {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	notifyDownloadsLocked()
}

func downloadBackground() {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	if dlFlag {
		dlFlag = false
		go downloadSupervisor(context.Background())
	}
}

func downloadSupervisor(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		coverLoop(ctx)
	}()
	for slot := 0; slot < maxComicWorkers; slot++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := &downloadWorker{slot: slot}
			w.loop(ctx)
		}()
	}
	defer wg.Wait()
	// Favorite sync can involve network I/O. It must not occupy a download worker.
	ticker := time.NewTicker(downloadPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			downloadMu.Lock()
			idle := downloadRunning && len(claimedComics) == 0
			downloadMu.Unlock()
			if idle && downloadClient().Token != "" {
				syncFavoritesIfIdle()
			}
		}
	}
}

func (w *downloadWorker) loop(ctx context.Context) {
	for ctx.Err() == nil {
		downloadMu.Lock()
		changed := downloadChanged
		enabled := w.slot < downloadComicCount
		downloadMu.Unlock()
		if enabled && w.tryDownload() {
			continue
		}
		var poll <-chan time.Time
		if enabled {
			poll = time.After(downloadPollInterval)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-poll:
		}
	}
}

func (w *downloadWorker) tryDownload() bool {
	defer func() {
		if v := recover(); v != nil {
			fmt.Printf("download worker panic: %v\n%s\n", v, debug.Stack())
		}
	}()
	return w.loadComic()
}

func (w *downloadWorker) stopped() bool {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	return !downloadRunning || w.slot >= downloadComicCount || (w.comic != nil && deletingComics[w.comic.ID])
}

func imageWorkerCount() int {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	return downloadThreadCount
}

func (w *downloadWorker) releaseLocked() {
	if w.comic == nil {
		return
	}
	id := w.comic.ID
	delete(claimedComics, id)
	if w.needsLogin && downloadClient().Token == "" {
		awaitingLogin[id] = true
	}
	if deletingComics[id] || w.slot >= downloadComicCount {
		notifyDownloadsLocked()
	}
	w.comic = nil
	w.ep = nil
	w.needsLogin = false
}

func (w *downloadWorker) release() {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	w.releaseLocked()
}

// Claim a comic only once, even when several workers receive the same signal.
func (w *downloadWorker) claimComic() *cc.ComicDownload {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	w.releaseLocked()
	if pendingIndex >= len(pendingComics) {
		list, err := cc.AllNeedDownload()
		if err != nil {
			return nil
		}
		pendingComics = list
		pendingIndex = 0
	}
	for pendingIndex < len(pendingComics) {
		c := pendingComics[pendingIndex]
		pendingIndex++
		if !claimedComics[c.ID] && !awaitingLogin[c.ID] && !deletingComics[c.ID] {
			claimedComics[c.ID] = true
			return &c
		}
	}
	return nil
}

// Do not remove files while a worker is still writing to this directory.
func downloadDelete() bool {
	if !deleteMu.TryLock() {
		return false
	}
	defer deleteMu.Unlock()
	c, err := cc.DeletingComic()
	if err != nil {
		panic(err)
	}
	if c == nil {
		return false
	}
	downloadMu.Lock()
	deletingComics[c.ID] = true
	claimed := claimedComics[c.ID]
	downloadMu.Unlock()
	if claimed {
		return false
	}
	if err := os.RemoveAll(downloadPath(c.ID)); err != nil {
		panic(err)
	}
	if err := cc.TrueDelete(c.ID); err != nil {
		panic(err)
	}
	downloadMu.Lock()
	defer downloadMu.Unlock()
	delete(deletingComics, c.ID)
	delete(awaitingLogin, c.ID)
	notifyDownloadsLocked()
	return true
}

func (w *downloadWorker) loadComic() bool {
	for downloadDelete() {
	}
	if w.stopped() {
		return false
	}
	w.comic = w.claimComic()
	if w.comic == nil {
		return false
	}
	defer func() {
		w.release()
		sendDownloadActivity()
	}()
	sendDownloadActivity()
	w.initComic()
	return true
}
