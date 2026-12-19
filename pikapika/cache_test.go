package pikapika

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/network_cache"
)

func TestShouldTouchRemoteImageThrottles(t *testing.T) {
	image := &comic_center.RemoteImage{}
	image.ID = 900001
	t.Cleanup(func() {
		remoteImageTouches.Lock()
		defer remoteImageTouches.Unlock()
		delete(remoteImageTouches.last, image.ID)
	})
	image.UpdatedAt = time.Now().Add(-2 * time.Hour)
	if !shouldTouchRemoteImage(image) {
		t.Fatal("old image should be touched")
	}
	if shouldTouchRemoteImage(image) {
		t.Fatal("touching the same image twice in one hour must be throttled")
	}
	image.UpdatedAt = time.Now()
	if shouldTouchRemoteImage(image) {
		t.Fatal("fresh image must not be touched")
	}
}

func TestCacheableSingleflightSharesReload(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_SINGLEFLIGHT_" + t.Name()
	var calls int32
	release := make(chan struct{})
	reload := func() (interface{}, error) {
		atomic.AddInt32(&calls, 1)
		<-release
		return map[string]string{"value": "ok"}, nil
	}

	var wg sync.WaitGroup
	results := make([]string, 12)
	errs := make([]error, len(results))
	for i := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errs[index] = cacheable(key, time.Hour, reload)
		}(i)
	}

	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("reload called %d times, want 1", got)
	}
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("call %d failed: %v", i, errs[i])
		}
		if results[i] != `{"value":"ok"}` {
			t.Fatalf("call %d got %q", i, results[i])
		}
	}
}

func TestCacheableReturnsStaleAndRefreshes(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_STALE_" + t.Name()
	network_cache.SaveCache(key, `{"value":"stale"}`)
	refreshEvent := make(chan struct{})
	oldNotify := EventNotify
	EventNotify = func(message string) {
		if strings.Contains(message, "CACHE_REFRESH") {
			select {
			case <-refreshEvent:
			default:
				close(refreshEvent)
			}
		}
	}
	t.Cleanup(func() { EventNotify = oldNotify })

	refreshed := make(chan struct{})
	var calls int32
	value, err := cacheable(key, -time.Hour, func() (interface{}, error) {
		atomic.AddInt32(&calls, 1)
		close(refreshed)
		return map[string]string{"value": "fresh"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if value != `{"value":"stale"}` {
		t.Fatalf("got %q, want stale value", value)
	}

	select {
	case <-refreshed:
	case <-time.After(2 * time.Second):
		t.Fatal("background refresh did not run")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		cached, ok := network_cache.LoadAnyCache(key)
		if ok && cached == `{"value":"fresh"}` {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache did not refresh, got %q", cached)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("reload called %d times, want 1", got)
	}
	select {
	case <-refreshEvent:
	case <-time.After(2 * time.Second):
		t.Fatal("CACHE_REFRESH event was not emitted")
	}
}

func TestCacheableSharesError(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_ERROR_" + t.Name()
	var calls int32
	release := make(chan struct{})
	expected := errors.New("reload failed")
	reload := func() (interface{}, error) {
		atomic.AddInt32(&calls, 1)
		<-release
		return nil, expected
	}

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, errs[index] = cacheable(key, time.Hour, reload)
		}(i)
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("reload called %d times, want 1", got)
	}
	for i := range errs {
		if !errors.Is(errs[i], expected) {
			t.Fatalf("call %d got %v", i, errs[i])
		}
	}
}

func TestCacheableKeepsStaleOnRefreshFailure(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_STALE_FAILURE_" + t.Name()
	network_cache.SaveCache(key, `{"value":"stale"}`)

	value, err := cacheable(key, -time.Hour, func() (interface{}, error) {
		return nil, errors.New("refresh failed")
	})
	if err != nil {
		t.Fatal(err)
	}
	if value != `{"value":"stale"}` {
		t.Fatalf("got %q, want stale value", value)
	}
	time.Sleep(100 * time.Millisecond)
	cached, ok := network_cache.LoadAnyCache(key)
	if !ok || cached != `{"value":"stale"}` {
		t.Fatalf("stale cache changed after failed refresh: %q", cached)
	}
}

func TestCacheableConcurrentStaleRefreshSingleflight(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_STALE_CONCURRENT_" + t.Name()
	network_cache.SaveCache(key, `{"value":"stale"}`)
	release := make(chan struct{})
	var calls int32
	reload := func() (interface{}, error) {
		atomic.AddInt32(&calls, 1)
		<-release
		return map[string]string{"value": "fresh"}, nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := cacheable(key, -time.Hour, reload)
			if err != nil || value != `{"value":"stale"}` {
				t.Errorf("stale call got %q, %v", value, err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("reload called %d times, want 1", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		cached, ok := network_cache.LoadAnyCache(key)
		if ok && cached == `{"value":"fresh"}` {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache did not refresh, got %q", cached)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCacheableSingleflightOverHTTP(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(30 * time.Millisecond)
		_, _ = io.WriteString(w, `{"value":"http"}`)
	}))
	t.Cleanup(server.Close)

	key := "TEST_HTTP_SINGLEFLIGHT_" + t.Name()
	reload := func() (interface{}, error) {
		response, err := http.Get(server.URL)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, err
		}
		return string(body), nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cacheable(key, time.Hour, reload); err != nil {
				t.Errorf("cacheable failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("server handled %d requests, want 1", got)
	}
}

func TestCacheableFreshCacheSkipsReload(t *testing.T) {
	network_cache.InitDBConnect(t.TempDir())
	key := "TEST_FRESH_HIT_" + t.Name()
	network_cache.SaveCache(key, `{"value":"fresh"}`)
	var calls int32
	value, err := cacheable(key, time.Hour, func() (interface{}, error) {
		atomic.AddInt32(&calls, 1)
		return map[string]string{"value": "reloaded"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if value != `{"value":"fresh"}` {
		t.Fatalf("got %q, want fresh cache", value)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("reload called %d times, want 0", got)
	}
}
