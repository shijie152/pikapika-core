package pikapika

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWebDAVFirstSync(t *testing.T) {
	setupBackendContract(t)
	for _, syncFile := range []func(string) error{mergeHistoriesFromWebDav, mergeLocalFavoritesFromWebDav} {
		for _, status := range []int{404, 403, 500, 200} {
			var created, written atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					w.WriteHeader(status)
					if status == 200 {
						fmt.Fprint(w, "invalid")
					}
				case "MKCOL":
					if r.URL.Path != "/share/pikapika/" {
						t.Errorf("wrong directory %s", r.URL.Path)
					}
					created.Store(true)
					w.WriteHeader(201)
				case "PUT":
					if !created.Load() {
						w.WriteHeader(409)
						return
					}
					if r.Header.Get("If-None-Match") != "*" {
						t.Error("missing creation guard")
					}
					written.Store(true)
					w.WriteHeader(201)
				default:
					w.WriteHeader(405)
				}
			}))
			err := syncFile(fmt.Sprintf(`{"root":"%s/share/pikapika/","file":"pk.histories","direction":"all"}`, server.URL))
			server.Close()
			if status == 404 {
				if err != nil || !written.Load() {
					t.Errorf("first sync failed: %v", err)
				}
			} else if err == nil || created.Load() || written.Load() {
				t.Errorf("unsafe write after status %d", status)
			}
		}
	}
}
