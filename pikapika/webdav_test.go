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

func TestWebDAVAddress(t *testing.T) {
	for _, root := range []string{"http://192.168.12:5005", "http://192.168.1.256", "http://127.1", "http://192.168.001.2", "http://2130706433", "http://user:password@host", "ftp://host", "https://host:65536", "http://host:0", "https://host/?secret=1"} {
		if _, err := newDAVClient(root, "", ""); err != errDAVAddress {
			t.Errorf("accepted %q", root)
		}
	}
	for _, root := range []string{"http://192.168.1.2:5005", "https://nas.local/books", "http://[::1]:5005", "http://nas/dav/中文 目录/"} {
		if _, err := newDAVClient(root, "", ""); err != nil {
			t.Errorf("rejected %q", root)
		}
	}
}

func TestWebDAVReadOnlyCheck(t *testing.T) {
	for _, status := range []int{207, 403, 404, 500, 200} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "PROPFIND" || r.Header.Get("Depth") != "0" || r.URL.Path != "/share/" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(status)
			if status == 207 {
				fmt.Fprint(w, `<multistatus xmlns="DAV:"><response><href>/share/</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`)
			}
		}))
		_, err := FlatInvoke("checkWebDAV", fmt.Sprintf(`{"root":"%s/share/"}`, server.URL))
		server.Close()
		if (err == nil) != (status == 207) {
			t.Errorf("status %d: %v", status, err)
		}
	}
}
