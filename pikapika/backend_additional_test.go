package pikapika

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/local_favorite"
	"pikapika/pikapika/database/pkz_center"
	"pikapika/pikapika/database/properties"
)

type backendFailTransport struct{}

func (backendFailTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("mock image network failure")
}

func seedCompletedBackendDownload(t *testing.T, id string) *comic_center.ComicDownload {
	t.Helper()
	comic := &comic_center.ComicDownload{}
	comic.ID = id
	comic.Title = "完成漫画"
	comic.Author = "作者"
	comic.EpsCount = 1
	comic.PagesCount = 1
	comic.Finished = true
	comic.ThumbLocalPath = id + "/logo"
	ep := comic_center.ComicDownloadEp{ID: id + "-ep", ComicId: id, EpOrder: 1, Title: "第一话"}
	if err := comic_center.CreateDownload(comic, &[]comic_center.ComicDownloadEp{ep}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(downloadDir, id, "1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downloadDir, id, "logo"), contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.FetchPictures(id, ep.ID, &[]comic_center.ComicDownloadPicture{{
		ID: id + "-pic", ComicId: id, EpId: ep.ID, EpOrder: 1,
		FileServer: "", Path: "p.png",
	}}); err != nil {
		t.Fatal(err)
	}
	picturePath := filepath.Join(downloadDir, id, "1", "1")
	if err := os.WriteFile(picturePath, contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.PictureSuccess(id, ep.ID, id+"-pic", int64(len(contractPNG())), "png", 1, 1, id+"/1/1"); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.EpSuccess(id, ep.ID); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.DownloadSuccess(id); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.UpdateDownloadLogo(id, int64(len(contractPNG())), "png", 1, 1, id+"/logo"); err != nil {
		t.Fatal(err)
	}
	got, err := comic_center.FindComicDownloadById(id)
	if err != nil || got == nil || !got.DownloadFinished {
		t.Fatalf("seed download = %+v, err=%v", got, err)
	}
	return got
}

func TestBackendWebServerHandlers(t *testing.T) {
	setupBackendContract(t)
	seedCompletedBackendDownload(t, "web1")

	checks := []struct {
		path string
		code int
		body string
	}{
		{"/", http.StatusOK, "Pikapika 下载"},
		{"/wrong", http.StatusNotFound, ""},
		{"/api/comics", http.StatusOK, "web1"},
		{"/api/comics/web1", http.StatusOK, "第一话"},
		{"/api/comics/web1/logo", http.StatusOK, ""},
		{"/api/comics/web1/eps/1/pictures/1", http.StatusOK, ""},
		{"/api/comics/web1/eps/no/pictures/1", http.StatusBadRequest, ""},
		{"/api/comics/web1/eps/1/other/1", http.StatusBadRequest, ""},
		{"/api/comics/missing", http.StatusNotFound, ""},
		{"/api/comics/missing/logo", http.StatusNotFound, ""},
		{"/api/comics/web1/eps/1/pictures/99", http.StatusNotFound, ""},
	}
	for _, tc := range checks {
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		w := httptest.NewRecorder()
		switch {
		case tc.path == "/" || tc.path == "/wrong":
			webHandleIndex(w, r)
		case tc.path == "/api/comics":
			webHandleComics(w, r)
		default:
			webHandleComicResource(w, r)
		}
		if w.Code != tc.code {
			t.Errorf("%s status = %d, want %d", tc.path, w.Code, tc.code)
		}
		if tc.body != "" && !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s body does not contain %q: %s", tc.path, tc.body, w.Body.String())
		}
	}

	// startWebServer/stopWebServer 的互斥和重复启动分支也走一遍。
	if err := stopWebServer(); err != nil {
		t.Fatal(err)
	}
	if err := startWebServer(); err != nil {
		t.Skipf("8080 is occupied, handler coverage already verified: %v", err)
	}
	if err := startWebServer(); err == nil {
		t.Error("starting web server twice should fail")
	}
	if err := stopWebServer(); err != nil {
		t.Fatal(err)
	}
}

func TestBackendRemoteConfigAndSwitchAddresses(t *testing.T) {
	setupBackendContract(t)
	var configBody = `{"links":{"site":"https://example.test"},"app":{"latest":"9.9.9"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config":
			_, _ = io.WriteString(w, configBody)
		case "/switch":
			_, _ = io.WriteString(w, `["127.0.0.1:1","127.0.0.1:2"]`)
		case "/bad":
			_, _ = io.WriteString(w, `not-json`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	u := server.URL
	oldHTTPTransport := defaultHttpClient.Transport
	defaultHttpClient.Transport = server.Client().Transport
	t.Cleanup(func() { defaultHttpClient.Transport = oldHTTPTransport })
	if err := properties.SaveProperty("configUrl", u+"/config"); err != nil {
		t.Fatal(err)
	}
	links, err := configLinks()
	if err != nil || links != `{"site":"https://example.test"}` {
		t.Fatalf("config links = %q, err=%v", links, err)
	}
	app, err := appConfig()
	if err != nil || app != `{"latest":"9.9.9"}` {
		t.Fatalf("app config = %q, err=%v", app, err)
	}
	if got, _ := proInfoAll(); !json.Valid([]byte(got)) {
		t.Fatalf("pro info is not JSON: %q", got)
	}
	for _, fn := range []func() error{reloadPro, reloadPatAccount, bindThisAccount, clearPat} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	if err := properties.SaveProperty("switchAddressUrl", u+"/switch"); err != nil {
		t.Fatal(err)
	}
	if err := reloadSwitchAddress(); err != nil {
		t.Fatal(err)
	}
	addresses := loadSwitchAddresses()
	if len(addresses) != 2 || addresses[1] != "127.0.0.1:2" {
		t.Fatalf("switch addresses = %v", addresses)
	}
	if err := resetSwitchAddress(); err != nil {
		t.Fatal(err)
	}
	if len(loadSwitchAddresses()) != 3 {
		t.Fatalf("reset addresses = %v", loadSwitchAddresses())
	}
	if err := properties.SaveProperty("configUrl", u+"/bad"); err != nil {
		t.Fatal(err)
	}
	if got, _ := configLinks(); got != "{}" {
		t.Fatalf("bad config links = %q", got)
	}
	if err := properties.SaveProperty("switchAddressUrl", u+"/bad"); err != nil {
		t.Fatal(err)
	}
	if err := reloadSwitchAddress(); err == nil {
		t.Fatal("invalid switch address response should fail")
	}
	if err := properties.SaveProperty("switchAddresses", `["]`); err != nil {
		t.Fatal(err)
	}
	if len(loadSwitchAddresses()) != 3 {
		t.Fatal("invalid stored switch addresses should use defaults")
	}
	if err := inputCdKey("test-key"); err != nil {
		t.Fatal(err)
	}
	if err := setPatAccessKey("test-access-key"); err != nil {
		t.Fatal(err)
	}
	if out, err := forgotPassword("forgot@example.com"); err != nil || !json.Valid([]byte(out)) {
		t.Fatalf("forgot password = %q, err=%v", out, err)
	}
	if out, err := resetPassword(`{"email":"forgot@example.com","questionNo":1,"answer":"answer"}`); err != nil || !json.Valid([]byte(out)) {
		t.Fatalf("reset password = %q, err=%v", out, err)
	}
	if _, err := resetPassword("{"); err == nil {
		t.Fatal("invalid reset password params should fail")
	}
	if err := importComicViewFormOff(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("missing imported history database should fail")
	}
}

func TestBackendPingAndBatchUtilities(t *testing.T) {
	setupBackendContract(t)
	if got, err := getHomeDir(); err != nil || got != homeDir {
		t.Fatalf("home dir = %q, err=%v", got, err)
	}
	if AppHomeDir() != homeDir {
		t.Fatal("AppHomeDir mismatch")
	}
	nested := filepath.Join(t.TempDir(), "a", "b")
	if err := mkdirs(nested); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(nested); err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := properties.SaveProperty("switchAddresses", fmt.Sprintf(`["%s"]`, listener.Addr().String())); err != nil {
		t.Fatal(err)
	}
	if ms, err := ping("0"); err != nil || ms == "" {
		t.Fatalf("ping = %q, err=%v", ms, err)
	}
	if ms, err := pingImg("0"); err != nil || ms == "" {
		t.Fatalf("ping image = %q, err=%v", ms, err)
	}
	for _, call := range []struct {
		fn  func(string) (string, error)
		arg string
	}{
		{ping, "bad"}, {ping, "2"}, {pingImg, "bad"}, {pingImg, "2"},
	} {
		if _, err := call.fn(call.arg); err == nil {
			t.Errorf("%s should fail", call.arg)
		}
	}
	if err := moveDownloadComic(`{"comicIdList":[],"customFolder":"x"}`); err != nil {
		t.Fatal(err)
	}
}

func TestBackendSubscribeAndHistoryWebDav(t *testing.T) {
	setupBackendContract(t)
	if err := addSubscribed("c1"); err != nil {
		t.Fatal(err)
	}
	if out, err := allSubscribed(); err != nil || !strings.Contains(out, "测试漫画") {
		t.Fatalf("subscribed = %q, err=%v", out, err)
	}
	if err := updateSubscribed(); err != nil {
		t.Fatal(err)
	}
	if err := updateSubscribedForce(); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.Subscribe(&comic_center.ComicSubscribe{ID: "skip", Title: "跳过", NewEpCount: 2}); err != nil {
		t.Fatal(err)
	}
	if err := updateSubscribesAll(false); err != nil {
		t.Fatal(err)
	}
	if got, _ := comic_center.LoadSubscribe("skip"); got.Title != "跳过" {
		t.Fatalf("skipped subscription changed: %+v", got)
	}

	var remoteFiles = map[string][]byte{}
	webdav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			remoteFiles[r.URL.Path] = b
			w.WriteHeader(http.StatusCreated)
			return
		}
		if r.Method == http.MethodGet {
			if b, ok := remoteFiles[r.URL.Path]; ok {
				_, _ = w.Write(b)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webdav.Close()
	if err := comic_center.ViewComicUpdateInfo(&comic_center.ComicView{ComicInfo: comic_center.ComicInfo{ComicSimple: comic_center.ComicSimple{ID: "dav1", Title: "远端前"}}}); err != nil {
		t.Fatal(err)
	}
	params := fmt.Sprintf(`{"root":%q,"username":"u","password":"p","file":"history.json","direction":"up"}`, webdav.URL)
	if err := mergeHistoriesFromWebDav(params); err != nil {
		t.Fatal(err)
	}
	if len(remoteFiles["/history.json"]) == 0 {
		t.Fatal("history was not uploaded")
	}
	remoteFiles["/history.json"] = []byte(`[{"id":"dav2","title":"远端后"}]`)
	params = fmt.Sprintf(`{"root":%q,"file":"history.json","direction":"all"}`, webdav.URL)
	if err := mergeHistoriesFromWebDav(params); err != nil {
		t.Fatal(err)
	}
	if got, _ := comic_center.LoadViewLog("dav2"); got == nil || got.Title != "远端后" {
		t.Fatalf("merged history = %+v", got)
	}
	badDirection := fmt.Sprintf(`{"root":%q,"file":"history.json","direction":"sideways"}`, webdav.URL)
	if err := mergeHistoriesFromWebDav(badDirection); err == nil {
		t.Fatal("unknown WebDAV direction should fail")
	}
	if err := mergeHistoriesFromWebDav("{"); err == nil {
		t.Fatal("invalid WebDAV params should fail")
	}

	folder, err := local_favorite.CreateFolder("本地")
	if err != nil {
		t.Fatal(err)
	}
	remoteFiles["/pk.local_favorites"] = []byte(fmt.Sprintf(`{"folders":[{"id":"remote-folder","name":"远端"}],"comics":[{"comicId":"dav-comic","folderId":"remote-folder","info":"{}"}]}`))
	if err := mergeLocalFavoritesFromWebDav(fmt.Sprintf(`{"root":%q}`, webdav.URL)); err != nil {
		t.Fatal(err)
	}
	if got, _ := local_favorite.GetFolder("remote-folder"); got == nil || got.Name != "远端" {
		t.Fatalf("remote folder = %+v (local folder %s)", got, folder.ID)
	}
	if got, _ := local_favorite.GetComic("dav-comic"); got == nil {
		t.Fatal("remote comic was not merged")
	}
}

func TestBackendPKZLoadErrors(t *testing.T) {
	setupBackendContract(t)
	pkz_center.InitDBConnect(t.TempDir())
	if _, err := pkzInfo(filepath.Join(t.TempDir(), "missing.pkz")); err == nil {
		t.Fatal("missing pkz should fail")
	}
	if _, err := loadPkzFile(`{"pkzPath":"missing.pkz","path":"x"}`); err == nil {
		t.Fatal("missing pkz path should fail")
	}
	if _, err := loadPkzFile("{"); err == nil {
		t.Fatal("invalid pkz params should fail")
	}
	if _, err := pkzComicViewLogs(""); err != nil {
		t.Fatal(err)
	}
}

func assertBackendFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("artifact %s is missing or empty: %v", path, err)
	}
}

func TestBackendExportImportFormats(t *testing.T) {
	setupBackendContract(t)
	seedCompletedBackendDownload(t, "export1")
	outDir := t.TempDir()
	params := func(extra string) string {
		return fmt.Sprintf(`{"comicId":"export1","dir":%q,"name":"%s"}`, outDir, extra)
	}

	oldZip := filepath.Join(outDir, "old.zip")
	if got, err := exportComicDownload(params("old")); err != nil || got != oldZip {
		t.Fatalf("old export = %q, err=%v", got, err)
	}
	assertBackendFile(t, oldZip)
	if _, err := exportComicDownload(params("old")); err == nil {
		t.Fatal("duplicate old export should fail")
	}
	if err := exportComicDownloadToJPG(params("jpg")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "jpg", "pictures", "0001_0001.png"))
	assertBackendFile(t, filepath.Join(outDir, "jpg", "data.js"))

	pkzParams := fmt.Sprintf(`{"comicIds":["export1"],"dir":%q,"name":"book"}`, outDir)
	if err := exportComicDownloadToPkz(pkzParams); err != nil {
		t.Fatal(err)
	}
	pkzPath := filepath.Join(outDir, "book.pkz")
	assertBackendFile(t, pkzPath)
	if info, err := pkzInfo(pkzPath); err != nil || !json.Valid([]byte(info)) {
		t.Fatalf("pkz info = %q, err=%v", info, err)
	}
	pkzData, err := loadPkzFile(fmt.Sprintf(`{"pkzPath":%q,"path":"PKZ-INFO"}`, pkzPath))
	if err != nil || pkzData == "" {
		t.Fatalf("pkz data = %q, err=%v", pkzData, err)
	}
	if err := exportComicDownloadToPkz(pkzParams); err == nil {
		t.Fatal("duplicate pkz export should fail")
	}

	if err := exportComicDownloadToPki(params("single")); err != nil {
		t.Fatal(err)
	}
	pkiPath := filepath.Join(outDir, "single.pki")
	assertBackendFile(t, pkiPath)
	if err := exportAnyComicDownloadsToPki(fmt.Sprintf(`{"comicIds":["export1"],"dir":%q}`, outDir)); err != nil {
		t.Fatal(err)
	}
	if matches, _ := filepath.Glob(filepath.Join(outDir, "pikapika-*.pki")); len(matches) == 0 {
		t.Fatal("batch pki was not created")
	}
	if err := exportAnyComicDownloadsToZip(fmt.Sprintf(`{"comicIds":["export1"],"dir":%q}`, outDir)); err != nil {
		t.Fatal(err)
	}
	if err := exportComicDownloadJpegZip(params("jpeg")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "jpeg.zip"))
	if err := exportComicDownloadToCbzsZip(params("cbzs")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "cbzs.zip"))
	if err := exportComicDownloadToEpub(params("book")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "book.epub"))
	if err := exportComicDownloadToPDF(params("book")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "book.pdf"))
	if err := exportComicDownloadToPDFFolder(params("pdf-folder")); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "pdf-folder", "第一话.pdf"))

	// 未完成任务也可以导出已完成的图片。
	incomplete := &comic_center.ComicDownload{}
	incomplete.ID = "incomplete"
	incomplete.Title = "未完成"
	incEp := comic_center.ComicDownloadEp{ID: "incomplete-ep", ComicId: "incomplete", EpOrder: 1, Title: "一话"}
	if err := comic_center.CreateDownload(incomplete, &[]comic_center.ComicDownloadEp{incEp}); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.FetchPictures("incomplete", incEp.ID, &[]comic_center.ComicDownloadPicture{{ID: "incomplete-pic", ComicId: "incomplete", EpId: incEp.ID, EpOrder: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(downloadDir, "incomplete", "1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downloadDir, "incomplete", "1", "1"), contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.PictureSuccess("incomplete", incEp.ID, "incomplete-pic", int64(len(contractPNG())), "png", 1, 1, "incomplete/1/1"); err != nil {
		t.Fatal(err)
	}
	if err := exportComicJpegsEvenNotFinish(fmt.Sprintf(`{"comicId":"incomplete","dir":%q,"name":"partial"}`, outDir)); err != nil {
		t.Fatal(err)
	}
	assertBackendFile(t, filepath.Join(outDir, "partial", "pictures", "0001_0001.png"))

	// 通过旧 ZIP 导入后，数据库和图片文件都应恢复。
	if err := comic_center.Deleting("export1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := comic_center.DeletingComic(); c != nil {
		if err := comic_center.TrueDelete(c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := importComicDownload(oldZip); err != nil {
		t.Fatal(err)
	}
	if c, _ := comic_center.FindComicDownloadById("export1"); c == nil || !c.DownloadFinished {
		t.Fatalf("imported download = %+v", c)
	}
	assertBackendFile(t, filepath.Join(downloadDir, "export1", "1", "1"))

	// PKI 导入走单独的 data.js 数组路径。
	if err := comic_center.Deleting("export1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := comic_center.DeletingComic(); c != nil {
		if err := comic_center.TrueDelete(c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := importComicDownloadPki(pkiPath); err != nil {
		t.Fatal(err)
	}
	if c, _ := comic_center.FindComicDownloadById("export1"); c == nil {
		t.Fatal("pki import did not restore comic")
	}

	// 归档目录入口会跳过子目录并容忍坏归档。
	archiveDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(archiveDir, "bad.zip"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(archiveDir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := importComicDownloadDir(archiveDir); err != nil {
		t.Fatal(err)
	}
	if _, err := zip.OpenReader(oldZip); err != nil {
		t.Fatal(err)
	}
}

func TestBackendDownloadWorkerStateAndPictureFlow(t *testing.T) {
	setupBackendContract(t)
	oldRunning, oldRestart := downloadRunning, downloadRestart
	oldPending, oldIndex := pendingComics, pendingIndex
	oldClaimed := claimedComics
	defer func() {
		downloadRunning, downloadRestart = oldRunning, oldRestart
		pendingComics, pendingIndex = oldPending, oldIndex
		claimedComics = oldClaimed
	}()

	downloadRunning = false
	downloadRestart = false
	if !downloadHasStop() {
		t.Fatal("stopped worker should stop")
	}
	downloadRunning = true
	downloadRestart = true
	if !downloadHasStop() || downloadRestart {
		t.Fatal("restart flag should stop once and clear")
	}
	if downloadHasStop() {
		t.Fatal("running worker should continue")
	}

	comic := &comic_center.ComicDownload{}
	comic.ID = "c1"
	comic.Title = "工作漫画"
	ep := comic_center.ComicDownloadEp{ID: "worker1-ep", ComicId: "c1", EpOrder: 1, Title: "第一话"}
	if err := comic_center.CreateDownload(comic, &[]comic_center.ComicDownloadEp{ep}); err != nil {
		t.Fatal(err)
	}
	pendingComics, pendingIndex = nil, 0
	claimedComics = map[string]bool{}
	worker := &downloadWorker{}
	claimed := worker.claimComic()
	if claimed == nil || claimed.ID != "c1" {
		t.Fatalf("claimed comic = %+v", claimed)
	}
	worker.comic = claimed
	if next := (&downloadWorker{}).claimComic(); next != nil {
		t.Fatalf("second claim = %+v", next)
	}
	claimed = worker.claimComic()
	if claimed == nil || claimed.ID != "c1" {
		t.Fatalf("released claim = %+v", claimed)
	}

	// 获取章节图片地址，并验证数据库状态。
	worker.comic = comic
	worker.ep = &ep
	if err := worker.fetchPictures(&ep); err != nil {
		t.Fatal(err)
	}
	pictures, err := comic_center.ListDownloadPictureByEpId(ep.ID)
	if err != nil || len(pictures) != 1 {
		t.Fatalf("fetched pictures = %+v, err=%v", pictures, err)
	}
	if err := os.MkdirAll(downloadPath("c1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := worker.downloadThePicture(&pictures[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := comic_center.FindDownloadPictureByOrder("c1", 1, 1); got == nil || !got.DownloadFinished {
		t.Fatalf("downloaded picture = %+v", got)
	}
	worker.ep = &ep
	worker.summaryEp()
	worker.summaryDownload()
	if got, _ := comic_center.FindComicDownloadById("c1"); got == nil || !got.DownloadFinished {
		t.Fatalf("summarized comic = %+v", got)
	}

	// 图片下载失败应标记失败而不是把错误泄漏给 worker 协程。
	failedComic := &comic_center.ComicDownload{}
	failedComic.ID = "failed-worker"
	failedComic.Title = "失败漫画"
	failedEp := comic_center.ComicDownloadEp{ID: "failed-worker-ep", ComicId: failedComic.ID, EpOrder: 1}
	if err := comic_center.CreateDownload(failedComic, &[]comic_center.ComicDownloadEp{failedEp}); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.FetchPictures(failedComic.ID, failedEp.ID, &[]comic_center.ComicDownloadPicture{{ID: "failed-worker-pic", ComicId: failedComic.ID, EpId: failedEp.ID, EpOrder: 1}}); err != nil {
		t.Fatal(err)
	}
	oldImageClient := imageHttpClient
	imageHttpClient = &http.Client{Transport: backendFailTransport{}}
	defer func() { imageHttpClient = oldImageClient }()
	failedPictures, _ := comic_center.ListDownloadPictureByEpId(failedEp.ID)
	worker.comic = failedComic
	worker.ep = &failedEp
	worker.downloadPicture(&failedPictures[0])
	if got, _ := comic_center.FindDownloadPictureByOrder(failedComic.ID, 1, 1); got == nil || !got.DownloadFailed {
		t.Fatalf("failed picture = %+v", got)
	}

	// 删除队列应删除数据库记录和本地目录。
	deleteComic := &comic_center.ComicDownload{}
	deleteComic.ID = "delete-worker"
	deleteComic.Title = "待删除"
	if err := comic_center.CreateDownload(deleteComic, &[]comic_center.ComicDownloadEp{}); err != nil {
		t.Fatal(err)
	}
	deleteDir := downloadPath(deleteComic.ID)
	if err := os.MkdirAll(deleteDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.Deleting(deleteComic.ID); err != nil {
		t.Fatal(err)
	}
	if !downloadDelete() {
		t.Fatal("downloadDelete should process queued comic")
	}
	if got, _ := comic_center.FindComicDownloadById(deleteComic.ID); got != nil {
		t.Fatal("deleted comic remains in DB")
	}
	if _, err := os.Stat(deleteDir); !os.IsNotExist(err) {
		t.Fatalf("deleted directory still exists: %v", err)
	}
}

func TestBackendDownloadAndExportHooks(t *testing.T) {
	setupBackendContract(t)
	comic := &comic_center.ComicDownload{}
	comic.ID = "hook1"
	comic.Title = "导出漫画"
	ep := &comic_center.ComicDownloadEp{ID: "hook1-ep", ComicId: "hook1", EpOrder: 2, Title: "第二话"}
	picture := &comic_center.ComicDownloadPicture{ID: "hook1-pic", ComicId: "hook1", EpId: ep.ID, EpOrder: ep.EpOrder, RankInEp: 3}
	output := t.TempDir()
	oldPath := downloadAndExportPath
	downloadAndExportPath = output
	defer func() { downloadAndExportPath = oldPath }()
	downloadAndExport(comic, ep, picture, contractPNG(), "jpeg")
	assertBackendFile(t, filepath.Join(output, "导出漫画", "02 - 第二话", "003.jpg"))

	if err := os.MkdirAll(filepath.Join(downloadDir, "hook1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downloadDir, "hook1", "logo"), contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	downloadAndExportLogo(comic)
	assertBackendFile(t, filepath.Join(output, "导出漫画", "logo.png"))
	if aliasFormat("jpeg") != "jpg" || aliasFormat("png") != "png" {
		t.Fatal("aliasFormat mapping is wrong")
	}
}

func TestBackendFlatInvokeLocalMaintenanceAndClientSetup(t *testing.T) {
	setupBackendContract(t)
	remoteDir = filepath.Join(t.TempDir(), "remote")
	if err := os.MkdirAll(remoteDir, 0700); err != nil {
		t.Fatal(err)
	}
	oldClientTransport, oldImageClient := client.Client.Transport, imageHttpClient
	oldSwitch, oldImageSwitch := switchAddress, imageSwitchAddress
	defer func() {
		client.Client.Transport, imageHttpClient = oldClientTransport, oldImageClient
		switchAddress, imageSwitchAddress = oldSwitch, oldImageSwitch
	}()
	if _, err := FlatInvoke("setProxy", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := FlatInvoke("getProxy", ""); err != nil || got != "" {
		t.Fatalf("proxy = %q, err=%v", got, err)
	}
	if _, err := FlatInvoke("setPassword", "pw"); err != nil {
		t.Fatal(err)
	}
	if got, err := FlatInvoke("getPassword", ""); err != nil || got != "pw" {
		t.Fatalf("password = %q, err=%v", got, err)
	}
	if _, err := FlatInvoke("clearToken", ""); err != nil {
		t.Fatal(err)
	}
	if token, _ := properties.LoadToken(); token != "" {
		t.Fatal("token was not cleared")
	}
	if got, err := FlatInvoke("loadDownloadAndExportPath", ""); err != nil || got != "" {
		t.Fatalf("export path = %q, err=%v", got, err)
	}

	comic := &comic_center.ComicDownload{}
	comic.ID = "invoke-download"
	comic.Title = "入口下载"
	ep := comic_center.ComicDownloadEp{ID: "invoke-ep", ComicId: comic.ID, EpOrder: 1, Title: "一话"}
	comicJSON, _ := json.Marshal(comic)
	epJSON, _ := json.Marshal(ep)
	if _, err := FlatInvoke("createDownload", fmt.Sprintf(`{"comic":%s,"epList":[%s]}`, comicJSON, epJSON)); err != nil {
		t.Fatal(err)
	}
	ep2 := comic_center.ComicDownloadEp{ID: "invoke-ep2", ComicId: comic.ID, EpOrder: 2, Title: "二话"}
	ep2JSON, _ := json.Marshal(ep2)
	if _, err := FlatInvoke("addDownload", fmt.Sprintf(`{"comic":%s,"epList":[%s]}`, comicJSON, ep2JSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("downloadPicturesByEpId", ep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("cleanNetworkCache", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("cleanImageCache", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("clean", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("autoClean", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("clientIpSet", ""); err != nil {
		t.Fatalf("client IP set error: %v", err)
	}

	if err := properties.SaveProperty("switchAddresses", `["a:1","b:2"]`); err != nil {
		t.Fatal(err)
	}
	if err := properties.SaveIntProperty("switchAddress", 2); err != nil {
		t.Fatal(err)
	}
	switchAddress = 2
	if got := switchAddressForDial(); got != "b:2" {
		t.Fatalf("switch address for dial = %q", got)
	}
	if err := properties.SaveProperty("switchAddresses", "bad"); err != nil {
		t.Fatal(err)
	}
	if got := switchAddressForDial(); got == "" {
		t.Fatal("fallback switch address should exist")
	}
	InitClient()
	if switchAddress != 2 {
		t.Fatalf("InitClient switch address = %d", switchAddress)
	}
}

func TestBackendGameAndGameCommentMock(t *testing.T) {
	setupBackendContract(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/comments/comment1/like" {
			_, _ = io.WriteString(w, `{"code":200,"data":{"action":"like"}}`)
			return
		}
		_, _ = io.WriteString(w, `<html><a class="layui-btn" href="one.zip">一</a><a class="layui-btn" href="two.zip">二</a></html>`)
	}))
	defer server.Close()
	u := server.URL
	oldTransport := client.Client.Transport
	client.Client.Transport = &picaMockTransport{target: mustURLForBackendTest(t, u), server: server}
	defer func() { client.Client.Transport = oldTransport }()
	result, err := downloadGame("https://game.eroge.xyz/hhh.php?id=1")
	if err != nil || !strings.Contains(result, "one.zip") {
		t.Fatalf("download game = %q, err=%v", result, err)
	}
	if _, err := downloadGame("https://example.com/game"); err == nil {
		t.Fatal("unsupported game URL should fail")
	}
	if _, err := FlatInvoke("switchLikeGameComment", `{"commentId":"comment1","gameId":"g1"}`); err != nil {
		t.Fatal(err)
	}
}

func TestBackendSocketExportImport(t *testing.T) {
	setupBackendContract(t)
	seedCompletedBackendDownload(t, "socket1")
	port, err := exportComicUsingSocket("socket1")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	tarGzip, err := io.ReadAll(conn)
	conn.Close()
	if err != nil || len(tarGzip) == 0 {
		t.Fatalf("socket archive = %d bytes, err=%v", len(tarGzip), err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(tarGzip))
	if err != nil {
		t.Fatal(err)
	}
	tarReader := tar.NewReader(reader)
	names := map[string]bool{}
	for {
		header, nextErr := tarReader.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		names[header.Name] = true
	}
	reader.Close()
	if !names["data.js"] || !names["index.html"] || !names["pictures/0001_0001"] {
		t.Fatalf("socket archive entries = %v", names)
	}
	if err := exportComicUsingSocketExit(); err != nil {
		t.Fatal(err)
	}

	if err := comic_center.Deleting("socket1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := comic_center.DeletingComic(); c != nil {
		if err := comic_center.TrueDelete(c.ID); err != nil {
			t.Fatal(err)
		}
	}
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		clientConn, acceptErr := server.Accept()
		if acceptErr == nil {
			_, _ = clientConn.Write(tarGzip)
			clientConn.Close()
		}
		server.Close()
	}()
	if err := importComicDownloadUsingSocket(server.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if got, _ := comic_center.FindComicDownloadById("socket1"); got == nil || !got.DownloadFinished {
		t.Fatalf("socket imported comic = %+v", got)
	}
}

func TestBackendWorkerSingleCycleAndRetryBranches(t *testing.T) {
	setupBackendContract(t)
	oldRunning, oldToken := downloadRunning, client.Token
	oldPending, oldIndex, oldClaimed := pendingComics, pendingIndex, claimedComics
	defer func() {
		downloadRunning, client.Token = oldRunning, oldToken
		pendingComics, pendingIndex, claimedComics = oldPending, oldIndex, oldClaimed
	}()
	downloadRunning = true
	downloadRestart = false
	pendingComics, pendingIndex, claimedComics = nil, 0, map[string]bool{}

	// 单轮 loadComic 应完成“认领 -> 初始化 -> 图片下载 -> 汇总”，不启动无限 loop。
	comic := &comic_center.ComicDownload{}
	comic.ID = "cycle1"
	comic.Title = "单轮漫画"
	ep := comic_center.ComicDownloadEp{ID: "cycle1-ep", ComicId: comic.ID, EpOrder: 1, Title: "一话"}
	if err := comic_center.CreateDownload(comic, &[]comic_center.ComicDownloadEp{ep}); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.FetchPictures(comic.ID, ep.ID, &[]comic_center.ComicDownloadPicture{{ID: "cycle1-pic", ComicId: comic.ID, EpId: ep.ID, EpOrder: 1, FileServer: "", Path: "p.png"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath("cycle1/1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(downloadPath("cycle1/1/1"), contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.PictureSuccess(comic.ID, ep.ID, "cycle1-pic", int64(len(contractPNG())), "png", 1, 1, "cycle1/1/1"); err != nil {
		t.Fatal(err)
	}
	worker := &downloadWorker{}
	worker.loadComic()
	if got, _ := comic_center.FindComicDownloadById(comic.ID); got == nil || !got.DownloadFinished {
		t.Fatalf("single-cycle comic = %+v", got)
	}

	// 有待下载图片时验证线程池的一轮完整执行（成功、章节/漫画汇总）。
	flow := &comic_center.ComicDownload{}
	flow.ID = "flow1"
	flow.Title = "线程池漫画"
	flowEp := comic_center.ComicDownloadEp{ID: "flow1-ep", ComicId: flow.ID, EpOrder: 1, Title: "一话"}
	if err := comic_center.CreateDownload(flow, &[]comic_center.ComicDownloadEp{flowEp}); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.FetchPictures(flow.ID, flowEp.ID, &[]comic_center.ComicDownloadPicture{{ID: "flow1-pic", ComicId: flow.ID, EpId: flowEp.ID, EpOrder: 1, FileServer: "", Path: "p.png"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadPath("flow1/1"), 0700); err != nil {
		t.Fatal(err)
	}
	worker.comic = flow
	worker.ep = &flowEp
	worker.initComic()
	if got, _ := comic_center.FindComicDownloadById(flow.ID); got == nil || !got.DownloadFinished {
		t.Fatalf("thread-pool comic = %+v", got)
	}

	// 未获取图片地址时，空 token 不发出章节请求。
	failed := &comic_center.ComicDownload{}
	failed.ID = "retry1"
	failed.Title = "重试漫画"
	failedEp := comic_center.ComicDownloadEp{ID: "retry1-ep", ComicId: failed.ID, EpOrder: 1, Title: "失败话"}
	if err := comic_center.CreateDownload(failed, &[]comic_center.ComicDownloadEp{failedEp}); err != nil {
		t.Fatal(err)
	}
	client.Token = ""
	worker.comic = failed
	worker.initComic()
	if got, _ := comic_center.LoadFirstNeedDownloadEp(failed.ID); got != nil {
		t.Fatalf("failed ep still pending = %+v", got)
	}
	if got, _ := comic_center.FindComicDownloadById(failed.ID); got == nil || !got.DownloadFailed {
		t.Fatalf("retry failure comic = %+v", got)
	}

	// 失败汇总分支单独验证。
	failed2 := &comic_center.ComicDownload{}
	failed2.ID = "summary-failed"
	failed2.Title = "汇总失败"
	failed2Ep := comic_center.ComicDownloadEp{ID: "summary-failed-ep", ComicId: failed2.ID, EpOrder: 1}
	if err := comic_center.CreateDownload(failed2, &[]comic_center.ComicDownloadEp{failed2Ep}); err != nil {
		t.Fatal(err)
	}
	worker.comic = failed2
	worker.summaryDownload()
	if got, _ := comic_center.FindComicDownloadById(failed2.ID); got == nil || !got.DownloadFailed {
		t.Fatalf("summary failed comic = %+v", got)
	}

	// 后台入口的已停止分支不启动 supervisor goroutine。
	oldFlag := dlFlag
	dlFlag = false
	downloadBackground()
	dlFlag = oldFlag

	// 启动初始化可在禁止后台线程时安全验证目录、数据库和全局路径。
	oldInit, oldDLFlag := initFlag, dlFlag
	oldRemote, oldDownload, oldTmp, oldHome := remoteDir, downloadDir, tmpDir, homeDir
	initFlag, dlFlag = false, false
	root := t.TempDir()
	InitPlugin(filepath.Join(root, "remote"), filepath.Join(root, "download"), filepath.Join(root, "tmp"))
	if !initFlag || AppHomeDir() != filepath.Dir(root) {
		t.Fatalf("InitPlugin paths: init=%v home=%q", initFlag, AppHomeDir())
	}
	initFlag, dlFlag = oldInit, oldDLFlag
	remoteDir, downloadDir, tmpDir, homeDir = oldRemote, oldDownload, oldTmp, oldHome
}

func TestBackendAutoCleanAndEventHooks(t *testing.T) {
	setupBackendContract(t)
	oldRemote := remoteDir
	remoteDir = t.TempDir()
	defer func() { remoteDir = oldRemote }()
	oldEvents := []string{}
	oldNotify := EventNotify
	EventNotify = func(message string) { oldEvents = append(oldEvents, message) }
	defer func() { EventNotify = oldNotify }()

	oldPath := filepath.Join(remoteDir, "old-cache.png")
	if err := os.WriteFile(oldPath, contractPNG(), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	oldImage := &comic_center.RemoteImage{
		FileServer: "mock", Path: "old-cache.png", LocalPath: "old-cache.png",
		FileSize: int64(len(contractPNG())), Format: "png", Width: 1, Height: 1,
	}
	oldImage.CreatedAt, oldImage.UpdatedAt = oldTime, oldTime
	if err := comic_center.SaveRemoteImage(oldImage); err != nil {
		t.Fatal(err)
	}
	if err := autoClean(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old cache file remains: %v", err)
	}
	if image := comic_center.FindRemoteImage("mock", "old-cache.png"); image != nil {
		t.Fatalf("old cache DB row remains: %+v", image)
	}

	onEvent("TEST", "payload")
	notifyExport("export payload")
	if len(oldEvents) != 2 || !strings.Contains(oldEvents[0], "TEST") || !strings.Contains(oldEvents[1], "EXPORT") {
		t.Fatalf("events = %v", oldEvents)
	}
}

func TestBackendAutoCleanBatchesAndToleratesMissingFiles(t *testing.T) {
	setupBackendContract(t)
	oldRemote := remoteDir
	remoteDir = t.TempDir()
	defer func() { remoteDir = oldRemote }()

	oldTime := time.Now().Add(-time.Hour)
	for i := 0; i < 12; i++ {
		path := fmt.Sprintf("batch-%02d.png", i)
		if i%2 == 0 {
			if err := os.WriteFile(filepath.Join(remoteDir, path), contractPNG(), 0600); err != nil {
				t.Fatal(err)
			}
		}
		image := &comic_center.RemoteImage{
			FileServer: "batch", Path: path, LocalPath: path,
			FileSize: int64(len(contractPNG())), Format: "png", Width: 1, Height: 1,
		}
		image.CreatedAt, image.UpdatedAt = oldTime, oldTime
		if err := comic_center.SaveRemoteImage(image); err != nil {
			t.Fatal(err)
		}
	}

	if err := autoCleanWithBatch(1, 5); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		path := fmt.Sprintf("batch-%02d.png", i)
		if image := comic_center.FindRemoteImage("batch", path); image != nil {
			t.Fatalf("old cache DB row remains: %+v", image)
		}
	}
	if err := autoCleanWithBatch(1, 5); err != nil {
		t.Fatalf("empty auto clean: %v", err)
	}
}

func mustURLForBackendTest(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
