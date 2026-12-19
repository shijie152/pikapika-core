package pikapika

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/local_favorite"
	"pikapika/pikapika/database/network_cache"
	"pikapika/pikapika/database/pkz_center"
	"pikapika/pikapika/database/properties"
)

// 数据相关包装测试: 初始化全部 DB (临时目录)
func setupDataTest(t *testing.T) {
	dir, err := os.MkdirTemp("", "data-pkg-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	comic_center.InitDBConnect(dir)
	local_favorite.InitDBConnect(dir)
	network_cache.InitDBConnect(dir)
	pkz_center.InitDBConnect(dir)
	properties.InitDBConnect(dir)
	remoteDir = dir
}

func mustDl(t *testing.T, id string) {
	t.Helper()
	dc := &comic_center.ComicDownload{}
	dc.ID = id
	dc.Title = "下载" + id
	dc.SelectedEpCount = 1
	eps := []comic_center.ComicDownloadEp{
		{ComicId: id, ID: id + "-e1", EpOrder: 0, Title: "第1话"},
	}
	if err := comic_center.CreateDownload(dc, &eps); err != nil {
		t.Fatal(err)
	}
}

// ---------- 下载数据包装 ----------

func TestAllDownloadsData(t *testing.T) {
	setupDataTest(t)
	mustDl(t, "d1")
	mustDl(t, "d2")

	out, err := allDownloads("")
	if err != nil {
		t.Fatal(err)
	}
	var list []comic_center.ComicDownload
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("downloads = %d", len(list))
	}
	// 空列表
	if out, _ := allDownloads(""); out == "" {
		t.Fatal("should not be empty")
	}
}

func TestDownloadEpListData(t *testing.T) {
	setupDataTest(t)
	mustDl(t, "e1")
	out, err := downloadEpList("e1")
	if err != nil {
		t.Fatal(err)
	}
	var eps []comic_center.ComicDownloadEp
	json.Unmarshal([]byte(out), &eps)
	if len(eps) != 1 || eps[0].Title != "第1话" {
		t.Fatalf("eps = %+v", eps)
	}
	// 不存在返回 []
	out, _ = downloadEpList("missing")
	if out != "[]" {
		t.Fatalf("missing = %q", out)
	}
}

func TestViewLogPageData(t *testing.T) {
	setupDataTest(t)
	v := &comic_center.ComicView{}
	v.ID = "v1"
	v.Title = "浏览1"
	if err := comic_center.ViewComicUpdateInfo(v); err != nil {
		t.Fatal(err)
	}
	out, err := viewLogPage(`{"offset":0,"limit":10}`)
	if err != nil {
		t.Fatal(err)
	}
	var list []comic_center.ComicView
	json.Unmarshal([]byte(out), &list)
	if len(list) != 1 || list[0].ID != "v1" {
		t.Fatalf("views = %+v", list)
	}
}

func TestLoadViewData(t *testing.T) {
	setupDataTest(t)
	// 未看过返回空
	if out, _ := loadView("nope"); out != "" {
		t.Fatalf("missing = %q", out)
	}
	v := &comic_center.ComicView{}
	v.ID = "lv1"
	v.Title = "看过"
	v.LastViewEpOrder = 2
	if err := comic_center.ViewComicUpdateInfo(v); err != nil {
		t.Fatal(err)
	}
	out, err := loadView("lv1")
	if err != nil {
		t.Fatal(err)
	}
	var got comic_center.ComicView
	json.Unmarshal([]byte(out), &got)
	if got.ID != "lv1" || got.LastViewEpOrder != 2 {
		t.Fatalf("loadView = %+v", got)
	}
}

func TestLoadViewsData(t *testing.T) {
	setupDataTest(t)
	for _, id := range []string{"lv1", "lv2"} {
		v := &comic_center.ComicView{}
		v.ID = id
		v.Title = id
		if err := comic_center.ViewComicUpdateInfo(v); err != nil {
			t.Fatal(err)
		}
	}
	out, err := loadViews(`["lv1","lv2","missing"]`)
	if err != nil {
		t.Fatal(err)
	}
	var views []comic_center.ComicView
	if err := json.Unmarshal([]byte(out), &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("views = %+v", views)
	}
}

func TestStoreViewEpData(t *testing.T) {
	setupDataTest(t)
	v := &comic_center.ComicView{}
	v.ID = "sv1"
	comic_center.ViewComicUpdateInfo(v)

	// 记录阅读位置
	if err := storeViewEp(`{"comicId":"sv1","epOrder":5,"epTitle":"第5话","pictureRank":9}`); err != nil {
		t.Fatal(err)
	}
	got, _ := comic_center.LoadViewLog("sv1")
	if got.LastViewEpOrder != 5 || got.LastViewEpTitle != "第5话" || got.LastViewPictureRank != 9 {
		t.Fatalf("pos = %+v", got)
	}
}

func TestLoadViewedListData(t *testing.T) {
	setupDataTest(t)
	v := &comic_center.ComicView{}
	v.ID = "vl1"
	comic_center.ViewComicUpdateInfo(v)

	out, err := loadViewedList(`["vl1","missing"]`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	json.Unmarshal([]byte(out), &ids)
	if len(ids) != 1 || ids[0] != "vl1" {
		t.Fatalf("viewed = %+v", ids)
	}
}

func TestLoadDownloadComicData(t *testing.T) {
	setupDataTest(t)
	// 不存在返回空
	if out, _ := loadDownloadComic("nope"); out != "" {
		t.Fatalf("missing = %q", out)
	}
	mustDl(t, "ld1")
	out, err := loadDownloadComic("ld1")
	if err != nil {
		t.Fatal(err)
	}
	var dl comic_center.ComicDownload
	json.Unmarshal([]byte(out), &dl)
	if dl.ID != "ld1" {
		t.Fatalf("download = %+v", dl)
	}
}

// ---------- 下载运行状态 ----------

func TestDownloadRunningState(t *testing.T) {
	old := downloadRunning
	defer func() { downloadRunning = old }()
	setDownloadRunning(true)
	if !getDownloadRunning() {
		t.Fatal("should be running")
	}
	setDownloadRunning(false)
	if getDownloadRunning() {
		t.Fatal("should be stopped")
	}
}

// ---------- 缓存路径 / 图片加载方式 (properties 数据) ----------

func TestCachePathData(t *testing.T) {
	setupDataTest(t)
	if p, _ := loadDownloadCachePath(); p != "" {
		t.Fatalf("default = %q", p)
	}
	if err := saveDownloadCachePath(`C:\Downloads`); err != nil {
		t.Fatal(err)
	}
	if p, _ := loadDownloadCachePath(); p != `C:\Downloads` {
		t.Fatalf("saved = %q", p)
	}
}

func TestUseApiClientLoadImageData(t *testing.T) {
	setupDataTest(t)
	if v, _ := getUseApiClientLoadImage(); v != "false" {
		t.Fatalf("default = %q", v)
	}
	if err := setUseApiClientLoadImage("true"); err != nil {
		t.Fatal(err)
	}
	if v, _ := getUseApiClientLoadImage(); v != "true" {
		t.Fatalf("saved = %q", v)
	}
}

// ---------- 下载移动包装 ----------

func TestMoveDownloadComicWrapper(t *testing.T) {
	setupDataTest(t)
	mustDl(t, "mv1")
	if err := moveDownloadComic(`{"comicIdList":["mv1"],"customFolder":"分组"}`); err != nil {
		t.Fatal(err)
	}
	dl, _ := comic_center.FindComicDownloadById("mv1")
	if dl.CustomFolder != "分组" {
		t.Fatalf("folder = %q", dl.CustomFolder)
	}
}

// ---------- 本地收藏单查 ----------

func TestGetLocalFavoriteComicData(t *testing.T) {
	setupDataTest(t)
	folder, _ := local_favorite.CreateFolder("f")
	local_favorite.AddComic("gc1", folder.ID, `{"id":"gc1"}`)

	out, err := getLocalFavoriteComic("gc1")
	if err != nil {
		t.Fatal(err)
	}
	var comic local_favorite.LocalFavoriteComic
	json.Unmarshal([]byte(out), &comic)
	if comic.ComicId != "gc1" {
		t.Fatalf("comic = %+v", comic)
	}
	// 未收藏返回空
	if out, _ := getLocalFavoriteComic("missing"); out != "" {
		t.Fatalf("missing = %q", out)
	}
}

func TestGetLocalFavoriteComicsData(t *testing.T) {
	setupDataTest(t)
	folder, _ := local_favorite.CreateFolder("f")
	local_favorite.AddComic("gc1", folder.ID, `{"id":"gc1"}`)
	local_favorite.AddComic("gc2", folder.ID, `{"id":"gc2"}`)

	out, err := getLocalFavoriteComics(`["gc1","gc2","missing"]`)
	if err != nil {
		t.Fatal(err)
	}
	var comics []local_favorite.LocalFavoriteComic
	if err := json.Unmarshal([]byte(out), &comics); err != nil {
		t.Fatal(err)
	}
	if len(comics) != 2 {
		t.Fatalf("comics = %+v", comics)
	}
	seen := map[string]bool{}
	for _, comic := range comics {
		seen[comic.ComicId] = true
	}
	if !seen["gc1"] || !seen["gc2"] {
		t.Fatalf("comics = %+v", comics)
	}
}

// ---------- 批量下载 (downloadAll) ----------

func TestDownloadAllBatch(t *testing.T) {
	_ = setupSyncTest(t)
	if err := downloadAll(`["ba1","ba2"]`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ba1", "ba2"} {
		if dl, _ := comic_center.FindComicDownloadById(id); dl == nil {
			t.Fatalf("%s not downloaded", id)
		}
	}
	// 批量中含已有下载的也不报错 (查重跳过)
	if err := downloadAll(`["ba1"]`); err != nil {
		t.Fatal(err)
	}
}

// ---------- PKZ 包装 ----------

func TestPkzWrappers(t *testing.T) {
	setupDataTest(t)
	// 查看 pkz (无需真实文件, 只测 DB 包装)
	if err := viewPkz(`{"fileName":"book.pkz","filePath":"C:/book.pkz"}`); err != nil {
		t.Fatal(err)
	}
	if err := viewPkzComic(`{"fileName":"book.pkz","filePath":"C:/book.pkz","comicId":"pkz-c1","comicTitle":"漫画"}`); err != nil {
		t.Fatal(err)
	}
	if err := viewPkzEpAndPicture(`{"fileName":"book.pkz","comicId":"pkz-c1","comicTitle":"漫画","epId":"e1","epName":"第1话","pictureRank":3}`); err != nil {
		t.Fatal(err)
	}
	// 查询日志
	out, err := pkzComicViewLogs("book.pkz")
	if err != nil {
		t.Fatal(err)
	}
	var logs []pkz_center.PkzComicViewLog
	json.Unmarshal([]byte(out), &logs)
	if len(logs) != 1 || logs[0].LastViewPictureRank != 3 {
		t.Fatalf("logs = %+v", logs)
	}
	out, err = pkzComicViewLogByPkzNameAndId(`{"fileName":"book.pkz","comicId":"pkz-c1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(out)) {
		t.Fatalf("invalid json: %q", out)
	}
	// 不存在的返回空
	if out, _ := pkzComicViewLogByPkzNameAndId(`{"fileName":"x","comicId":"y"}`); out != "" {
		t.Fatalf("missing = %q", out)
	}
}

// ---------- 图片格式转换 (数据相关) ----------

func TestConvertImageToJPEG100(t *testing.T) {
	setupDataTest(t)
	// 运行时生成合法 PNG
	dir := t.TempDir()
	src := filepath.Join(dir, "test.png")
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := convertImageToJPEG100(`{"path":"` + src + `","dir":"` + dir + `"}`); err != nil {
		t.Fatal(err)
	}
	jpg := filepath.Join(dir, "test.png.jpg")
	if _, err := os.Stat(jpg); err != nil {
		t.Fatalf("jpg not created: %v", err)
	}
	// 不存在的文件报错
	if err := convertImageToJPEG100(`{"path":"/nope.png","dir":"` + dir + `"}`); err == nil {
		t.Fatal("missing file should error")
	}
	// 非法 JSON
	if err := convertImageToJPEG100(`not-json`); err == nil {
		t.Fatal("invalid json should error")
	}
}

func TestDownloadFilters(t *testing.T) {
	setupDataTest(t)
	mustDl(t, "Atlas")
	mustDl(t, "Atlas2")
	mustDl(t, "Other")
	if err := comic_center.MoveDownloadToFolder([]string{"Atlas", "Other"}, "书架"); err != nil {
		t.Fatal(err)
	}
	if _, err := local_favorite.CreateFolder("收藏"); err != nil {
		t.Fatal(err)
	}
	if names, err := FlatInvoke("allCustomFolders", "downloads"); err != nil || names != `["书架"]` {
		t.Errorf("download folders = %s, %v", names, err)
	}
	for _, tc := range []struct {
		params string
		count  int
	}{
		{"", 3},
		{`{"search":"atlas"}`, 2},
		{`{"search":"zz987"}`, 0},
		{`{"search":"%"}`, 0},
		{`{"customFolder":"书架"}`, 2},
		{`{"customFolder":"收藏"}`, 0},
		{`{"search":" 下载ATLAS ","customFolder":"书架"}`, 1},
	} {
		out, err := FlatInvoke("allDownloads", tc.params)
		var list []comic_center.ComicDownload
		if err != nil || json.Unmarshal([]byte(out), &list) != nil || len(list) != tc.count {
			t.Errorf("allDownloads(%s) returned %d items, want %d, err=%v", tc.params, len(list), tc.count, err)
		} else if tc.count == 1 && list[0].ID != "Atlas" {
			t.Errorf("unexpected match %s", list[0].ID)
		}
	}
}
