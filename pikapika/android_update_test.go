package pikapika

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAPK = "signed test package"

func testManifest() string {
	return fmt.Sprintf(`{"versionCode":42,"versionName":"1.8.23","notes":"changes","apks":{"arm64-v8a":{"size":%d,"sha256":"%x"}}}`, len(testAPK), sha256.Sum256([]byte(testAPK)))
}

func TestAndroidUpdateWebDAV(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected write %s", r.Method)
		}
		if user, pw, ok := r.BasicAuth(); !ok || user != "user" || pw != "fixture" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/share/pk.updates/latest.json":
			io.WriteString(w, testManifest())
		case "/share/pk.updates/42/app-arm64-v8a-release.apk":
			io.WriteString(w, testAPK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p := updateRequest{Root: server.URL + "/share", Username: "user", Password: "fixture", Source: "webdav", ABI: "arm64-v8a"}
	run := func() (string, error) { data, _ := json.Marshal(p); return AndroidUpdate(string(data), dir) }
	meta, err := run()
	if err != nil || !strings.Contains(meta, `"code":42`) {
		t.Fatal(meta, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("downloaded during check")
	}
	p.Code = 42
	p.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(testAPK)))
	if _, err = run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "update.apk"))
	if err != nil || string(data) != testAPK {
		t.Fatal(err)
	}
}

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAndroidUpdatePrivateRelease(t *testing.T) {
	p := updateRequest{Repo: "owner/private", Token: "secret", ABI: "arm64-v8a", Code: 42, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(testAPK)))}
	read, err := githubUpdateReader(p, updateTransport(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		status := 200
		var data string
		if r.URL.Host == "api.github.com" && r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no auth")
		}
		switch r.URL.Path {
		case "/repos/owner/private/releases/latest":
			data = `{"assets":[{"name":"latest.json","id":11},{"name":"app-arm64-v8a-release.apk","id":12}]}`
		case "/repos/owner/private/releases/assets/11":
			data = testManifest()
		case "/repos/owner/private/releases/assets/12":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Error("expected asset request")
			}
			status = 302
			h.Set("Location", "https://storage.example.invalid/blob")
		case "/blob":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("leaked token")
			}
			data = testAPK
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data)), Header: h, Request: r}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fetchAndroidUpdate(p, t.TempDir(), read); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidUpdateRejectsInvalidDownloads(t *testing.T) {
	dir := t.TempDir()
	p := updateRequest{ABI: "arm64-v8a", Code: 42, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(testAPK)))}
	for _, data := range []string{"bad", testAPK + "extra", strings.Repeat("X", len(testAPK)), testAPK} {
		if data == testAPK {
			p.Code++
		}
		_, err := fetchAndroidUpdate(p, dir, func(name string, code int64) (io.ReadCloser, error) {
			if name == "latest.json" {
				return io.NopCloser(strings.NewReader(testManifest())), nil
			}
			if code != p.Code {
				t.Fatal("downloading a different release")
			}
			return io.NopCloser(strings.NewReader(data)), nil
		})
		if err == nil {
			t.Fatal("bad download accepted")
		}
		if files, _ := os.ReadDir(dir); len(files) != 0 {
			t.Fatal("partial files retained")
		}
	}
}

func TestAndroidUpdatePublicRelease(t *testing.T) {
	p := updateRequest{Repo: "owner/public", ABI: "arm64-v8a", Code: 42, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(testAPK)))}
	read, err := githubUpdateReader(p, updateTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected credentials")
		}
		var data string
		switch r.URL.String() {
		case "https://github.com/owner/public/releases/latest/download/latest.json":
			data = testManifest()
		case "https://github.com/owner/public/releases/latest/download/app-arm64-v8a-release.apk":
			data = testAPK
		default:
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data)), Request: r}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fetchAndroidUpdate(p, t.TempDir(), read); err != nil {
		t.Fatal(err)
	}
}
