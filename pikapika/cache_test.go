package pikapika

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pikapika/pikapika/database/network_cache"
)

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
