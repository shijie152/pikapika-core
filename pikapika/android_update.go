package pikapika

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/studio-b12/gowebdav"
)

type updateRequest struct {
	Source, ABI, Repo, Token, Root, Username, Password string
	// An empty digest requests metadata only. Otherwise pin the user's selection.
	Digest string
	Code   int64
}
type updateAsset struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type updateManifest struct {
	VersionCode int64                  `json:"versionCode"`
	VersionName string                 `json:"versionName"`
	Notes       string                 `json:"notes"`
	APKs        map[string]updateAsset `json:"apks"`
}
type updateReader func(name string, code int64) (io.ReadCloser, error)

var updateRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*/[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
var errUpdateInvalid = errors.New("invalid_manifest")

func githubUpdateReader(p updateRequest, transport http.RoundTripper) (updateReader, error) {
	if !updateRepo.MatchString(p.Repo) {
		return nil, errors.New("github_config")
	}
	base := "https://api.github.com/repos/" + p.Repo + "/releases/"
	client := http.Client{Transport: transport, Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 5 || req.URL.User != nil {
			return errors.New("redirect")
		}
		// GitHub redirects private assets to signed storage URLs.
		req.Header.Del("Authorization")
		return nil
	}}
	get := func(path, accept string, timeout time.Duration) (io.ReadCloser, error) {
		req, err := http.NewRequest("GET", base+path, nil)
		if err != nil {
			return nil, errors.New("github_config")
		}
		if p.Token != "" {
			req.Header.Set("Authorization", "Bearer "+p.Token)
		}
		req.Header.Set("Accept", accept)
		client.Timeout = timeout
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("network")
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return nil, fmt.Errorf("http_%d", resp.StatusCode)
		}
		return resp.Body, nil
	}
	if p.Token == "" {
		base = "https://github.com/" + p.Repo + "/releases/latest/download/"
		return func(name string, code int64) (io.ReadCloser, error) {
			timeout := 20 * time.Second
			if code > 0 {
				timeout = 10 * time.Minute
			}
			return get(name, "application/octet-stream", timeout)
		}, nil
	}
	body, err := get("latest", "application/vnd.github+json", 20*time.Second)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var release struct {
		Draft, Prerelease bool
		Assets            []struct {
			ID   int64
			Name string
		}
	}
	if json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&release) != nil || release.Draft || release.Prerelease {
		return nil, errUpdateInvalid
	}
	assets := map[string]int64{}
	for _, a := range release.Assets {
		assets[a.Name] = a.ID
	}
	return func(name string, code int64) (io.ReadCloser, error) {
		id := assets[name]
		if id <= 0 {
			return nil, errors.New("http_404")
		}
		timeout := 20 * time.Second
		if code > 0 {
			timeout = 10 * time.Minute
		}
		return get("assets/"+strconv.FormatInt(id, 10), "application/octet-stream", timeout)
	}, nil
}

func davUpdateReader(p updateRequest) (updateReader, error) {
	client, err := newDAVClient(p.Root, p.Username, p.Password)
	if err != nil {
		return nil, errors.New("dav_config")
	}
	return func(name string, code int64) (io.ReadCloser, error) {
		path := "/pk.updates/"
		if code > 0 {
			client.SetTimeout(10 * time.Minute)
			path += strconv.FormatInt(code, 10) + "/"
		}
		stream, err := client.ReadStream(path + name)
		if err != nil {
			for _, status := range []int{401, 403, 404} {
				if gowebdav.IsErrCode(err, status) {
					return nil, fmt.Errorf("http_%d", status)
				}
			}
			return nil, errors.New("network")
		}
		return stream, nil
	}, nil
}

// AndroidUpdate only reads known asset names. A manifest cannot select a
// download host, a local path, or a different GitHub repository.
func AndroidUpdate(request, cacheDir string) (string, error) {
	var p updateRequest
	if json.Unmarshal([]byte(request), &p) != nil {
		return "", errUpdateInvalid
	}
	var read updateReader
	var err error
	switch p.Source {
	case "github":
		read, err = githubUpdateReader(p, nil)
	case "webdav":
		read, err = davUpdateReader(p)
	default:
		return "", errUpdateInvalid
	}
	if err != nil {
		return "", err
	}
	return fetchAndroidUpdate(p, cacheDir, read)
}

func fetchAndroidUpdate(p updateRequest, cacheDir string, read updateReader) (string, error) {
	switch p.ABI {
	case "arm64-v8a", "armeabi-v7a", "x86_64":
	default:
		return "", errors.New("unsupported_abi")
	}
	body, err := read("latest.json", 0)
	if err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(body, 128*1024+1))
	body.Close()
	if err != nil {
		return "", errors.New("network")
	}
	var m updateManifest
	if len(raw) > 128*1024 || json.Unmarshal(raw, &m) != nil || m.VersionCode < 1 || m.VersionCode > 2100000000 || m.VersionName == "" || len(m.VersionName) > 100 || len(m.Notes) > 32000 {
		return "", errUpdateInvalid
	}
	asset, ok := m.APKs[p.ABI]
	if !ok {
		return "", errors.New("unsupported_abi")
	}
	digest, err := hex.DecodeString(asset.SHA256)
	if err != nil || len(digest) != sha256.Size || asset.Size <= 0 || asset.Size > 512<<20 {
		return "", errUpdateInvalid
	}
	if p.Digest == "" {
		return serialize(map[string]any{"code": m.VersionCode, "name": m.VersionName, "notes": m.Notes, "size": asset.Size, "digest": asset.SHA256}, nil)
	}
	if p.Digest != asset.SHA256 || p.Code != m.VersionCode {
		return "", errors.New("changed")
	}
	stream, err := read("app-"+p.ABI+"-release.apk", m.VersionCode)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	if os.MkdirAll(cacheDir, 0700) != nil {
		return "", errors.New("storage")
	}
	tmp, err := os.CreateTemp(cacheDir, "update-*.part")
	if err != nil {
		return "", errors.New("storage")
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(stream, asset.Size+1))
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return "", errors.New("transfer")
	}
	if n != asset.Size || hex.EncodeToString(sum.Sum(nil)) != asset.SHA256 {
		return "", errors.New("checksum")
	}
	if os.Rename(tmp.Name(), filepath.Join(cacheDir, "update.apk")) != nil {
		return "", errors.New("storage")
	}
	return "ok", nil
}
