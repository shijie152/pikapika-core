package pikapika

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"pikapika/pikapika/database/comic_center"
)

// 图片数据解码逻辑

func TestDecodeInfoFromBuff(t *testing.T) {
	// 合法 PNG
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buff bytes.Buffer
	if err := png.Encode(&buff, img); err != nil {
		t.Fatal(err)
	}
	decoded, format, err := decodeInfoFromBuff(buff.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if format != "png" {
		t.Fatalf("format = %q", format)
	}
	if decoded.Bounds().Dx() != 2 || decoded.Bounds().Dy() != 2 {
		t.Fatalf("size = %v", decoded.Bounds())
	}
	// 非法数据报错
	if _, _, err := decodeInfoFromBuff([]byte("not-an-image")); err == nil {
		t.Fatal("invalid buffer should error")
	}
	// 空数据报错
	if _, _, err := decodeInfoFromBuff(nil); err == nil {
		t.Fatal("empty buffer should error")
	}
}

func TestDecodeFromFile(t *testing.T) {
	setupDataTest(t)
	dir := t.TempDir()
	// 写 PNG
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	f, _ := os.Create(filepath.Join(dir, "a.png"))
	png.Encode(f, img)
	f.Close()

	buff, decoded, format, err := decodeFromFile(filepath.Join(dir, "a.png"))
	if err != nil {
		t.Fatal(err)
	}
	if len(buff) == 0 || decoded == nil || format != "png" {
		t.Fatalf("decode = %d bytes, %v, %q", len(buff), decoded, format)
	}
	// 不存在报错
	if _, _, _, err := decodeFromFile(filepath.Join(dir, "nope.png")); err == nil {
		t.Fatal("missing file should error")
	}
	// 非图片文件报错
	bad := filepath.Join(dir, "bad.png")
	os.WriteFile(bad, []byte("text"), 0600)
	if _, _, _, err := decodeFromFile(bad); err == nil {
		t.Fatal("non-image should error")
	}
}

func TestDecodeFromCache(t *testing.T) {
	setupDataTest(t)
	// 未命中
	if _, _, _, err := decodeFromCache("s1", "/nope.png"); err == nil {
		t.Fatal("missing cache should error")
	}
	// 写入缓存文件 + DB 记录
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	f, _ := os.Create(filepath.Join(dir, "c.png"))
	png.Encode(f, img)
	f.Close()
	// remoteDir 已指向 setup 的临时目录, 把文件放进去
	rel := "cached.png"
	os.WriteFile(filepath.Join(remoteDir, rel), readFileBytes(t, filepath.Join(dir, "c.png")), 0600)
	if err := comic_center.SaveRemoteImage(&comic_center.RemoteImage{
		FileServer: "s1", Path: "/c.png", LocalPath: rel,
	}); err != nil {
		t.Fatal(err)
	}
	buff, decoded, format, err := decodeFromCache("s1", "/c.png")
	if err != nil {
		t.Fatal(err)
	}
	if len(buff) == 0 || decoded == nil || format != "png" {
		t.Fatalf("cache decode = %d, %v, %q", len(buff), decoded, format)
	}
	// 缓存记录存在但文件缺失 -> 报错
	rel2 := "missing-file.png"
	if err := comic_center.SaveRemoteImage(&comic_center.RemoteImage{
		FileServer: "s1", Path: "/m.png", LocalPath: rel2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := decodeFromCache("s1", "/m.png"); err == nil {
		t.Fatal("missing cache file should error")
	}
}

func TestDecodeFromUrl(t *testing.T) {
	// 独立 mock: 返回合法 PNG
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buff bytes.Buffer
	png.Encode(&buff, img)
	server := newMockImageServer(t, buff.Bytes())

	old := imageHttpClient
	imageHttpClient = server.Client()
	defer func() { imageHttpClient = old }()

	// 正常下载
	out, decoded, format, err := decodeFromUrl(server.URL, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 || decoded == nil || format != "png" {
		t.Fatalf("decode = %d bytes, %v, %q", len(out), decoded, format)
	}
	// 404
	if _, _, _, err := decodeFromUrl(server.URL, "missing.png"); err == nil {
		t.Fatal("404 should error")
	}
	// 非图片内容
	if _, _, _, err := decodeFromUrl(server.URL, "text.txt"); err == nil {
		t.Fatal("non-image content should error")
	}
}

func newMockImageServer(t *testing.T, pngBuff []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/static/a.png", func(w http.ResponseWriter, r *http.Request) {
		w.Write(pngBuff)
	})
	mux.HandleFunc("/static/text.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not an image"))
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func readFileBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeFromUrlFallsBackToOriginalServer(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buff bytes.Buffer
	png.Encode(&buff, img)
	working := newMockImageServer(t, buff.Bytes())
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	oldClient := imageHttpClient
	oldSwitch := imageSwitchAddress
	oldMirror, hadMirror := imageSwitchAddresses[99]
	imageHttpClient = working.Client()
	imageSwitchAddress = 99
	imageSwitchAddresses[99] = failing.URL
	t.Cleanup(func() {
		imageHttpClient = oldClient
		imageSwitchAddress = oldSwitch
		if hadMirror {
			imageSwitchAddresses[99] = oldMirror
		} else {
			delete(imageSwitchAddresses, 99)
		}
	})

	if _, _, _, err := decodeFromUrl(working.URL, "a.png"); err != nil {
		t.Fatalf("fallback should load from original server: %v", err)
	}
}

func TestDecodeFromUrlReportsFinalFailure(t *testing.T) {
	failingPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failingPrimary.Close)
	failingBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(failingBackup.Close)

	oldClient := imageHttpClient
	oldSwitch := imageSwitchAddress
	oldMirror, hadMirror := imageSwitchAddresses[98]
	imageHttpClient = failingBackup.Client()
	imageSwitchAddress = 98
	imageSwitchAddresses[98] = failingPrimary.URL
	t.Cleanup(func() {
		imageHttpClient = oldClient
		imageSwitchAddress = oldSwitch
		if hadMirror {
			imageSwitchAddresses[98] = oldMirror
		} else {
			delete(imageSwitchAddresses, 98)
		}
	})

	if _, _, _, err := decodeFromUrl(failingBackup.URL, "a.png"); err == nil {
		t.Fatal("expected final failure after retry")
	}
}
