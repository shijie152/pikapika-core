package pikapika

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/local_favorite"
	"pikapika/pikapika/database/properties"
)

// 最小的 1x1 PNG
var tinyPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41,
	0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
	0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00,
	0x45, 0xCE, 0xDB, 0x05, 0x00, 0x00, 0x00, 0x00,
	0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
}

// mockTransport 把请求转发到 httptest server
type picaMockTransport struct {
	target *url.URL
	server *httptest.Server
}

func (m *picaMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	req2.URL.Scheme = m.target.Scheme
	req2.URL.Host = m.target.Host
	return m.server.Client().Transport.RoundTrip(req2)
}

// setupSyncTest 初始化: mock pica 服务器 + 各 DB (临时目录)
// 返回 onlineFavourites 切片引用, 测试可往其中添加在线收藏的漫画id
func setupSyncTest(t *testing.T) *[]string {
	// 记录请求路径
	var requests []string
	mux := http.NewServeMux()
	// 在线收藏列表 (测试可通过闭包变量修改)
	onlineFavourites := []string{}
	mux.HandleFunc("/users/favourite", func(w http.ResponseWriter, r *http.Request) {
		docs := ""
		for i, id := range onlineFavourites {
			if i > 0 {
				docs += ","
			}
			docs += fmt.Sprintf(`{"_id": "%s", "title": "在线收藏%s", "author": "a", "pagesCount": 10, "epsCount": 2, "finished": false, "categories": [], "thumb": {"originalName": "t.png", "path": "t.png", "fileServer": ""}, "likesCount": 0}`, id, id)
		}
		w.Write([]byte(fmt.Sprintf(`{
			"code": 200,
			"data": {"comics": {
				"docs": [%s],
				"total": %d, "limit": 100, "page": 1, "pages": 1
			}}
		}`, docs, len(onlineFavourites))))
	})
	mux.HandleFunc("/comics/", func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		// 章节列表
		if strings.HasSuffix(r.URL.Path, "/eps") {
			comicId := strings.TrimPrefix(strings.TrimSuffix(r.URL.Path, "/eps"), "/comics/")
			w.Write([]byte(fmt.Sprintf(`{
				"code": 200,
				"data": {"eps": {
					"docs": [
						{"_id": "%s-ep-1", "title": "第1话", "order": 1, "updated_at": "2020-01-01T00:00:00Z"},
						{"_id": "%s-ep-2", "title": "第2话", "order": 2, "updated_at": "2020-01-01T00:00:00Z"}
					],
					"total": 2, "limit": 100, "page": 1, "pages": 1
				}}
			}`, comicId, comicId)))
			return
		}
		// 漫画详情
		comicId := strings.TrimPrefix(r.URL.Path, "/comics/")
		w.Write([]byte(fmt.Sprintf(`{
			"code": 200,
			"data": {"comic": {
				"_id": "%s",
				"title": "漫画%s",
				"author": "作者",
				"pagesCount": 100,
				"epsCount": 2,
				"finished": true,
				"categories": ["热血", "冒险"],
				"thumb": {"originalName": "thumb.png", "fileServer": "%s", "path": "img/thumb.png"},
				"likesCount": 10,
				"description": "描述",
				"chineseTeam": "汉化组",
				"tags": ["tag1"],
				"allowDownload": true,
				"viewsCount": 5,
				"isFavourite": false,
				"isLiked": false,
				"commentsCount": 3
			}}
		}`, comicId, comicId, "")))
	})
	// 封面图
	mux.HandleFunc("/static/", func(w http.ResponseWriter, r *http.Request) {
		w.Write(tinyPNG)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// 临时目录 + 各 DB
	dir, err := os.MkdirTemp("", "sync-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	comic_center.InitDBConnect(dir)
	local_favorite.InitDBConnect(dir)
	properties.InitDBConnect(dir)
	downloadDir = dir
	remoteDir = dir

	// 替换 client 的 transport 指向 mock
	u, _ := url.Parse(server.URL)
	client.Client.Transport = &picaMockTransport{target: u, server: server}

	// 重置同步状态
	favSyncMutex.Lock()
	lastFavSyncAt = time.Time{}
	favSyncMutex.Unlock()

	return &onlineFavourites
}

func addFavorite(t *testing.T, folderId string, comicId string) {
	t.Helper()
	if err := local_favorite.AddComic(comicId, folderId, "{}"); err != nil {
		t.Fatal(err)
	}
}

// 同步后漫画详情应已入库
func assertDownloadExists(t *testing.T, comicId string) {
	t.Helper()
	c, err := comic_center.FindComicDownloadById(comicId)
	if err != nil || c == nil {
		t.Fatalf("download %s missing: %v", comicId, err)
	}
	if c.Title != "漫画"+comicId {
		t.Errorf("title = %q", c.Title)
	}
	eps, err := comic_center.ListDownloadEpByComicId(comicId)
	if err != nil || len(eps) != 2 {
		t.Fatalf("eps for %s = %d, %v", comicId, len(eps), err)
	}
}

func TestSyncAutoDownloadFavorites(t *testing.T) {
	_ = setupSyncTest(t)
	folder, err := local_favorite.CreateFolder("f")
	if err != nil {
		t.Fatal(err)
	}
	// 3 个收藏, 其中一个先手动加进下载列表
	addFavorite(t, folder.ID, "c1")
	addFavorite(t, folder.ID, "c2")
	addFavorite(t, folder.ID, "c3")
	dc := comic_center.ComicDownload{}
	dc.ID = "c1"
	if err := comic_center.CreateDownload(&dc, &[]comic_center.ComicDownloadEp{}); err != nil {
		t.Fatal(err)
	}

	out, err := syncAutoDownloadFavorites("")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Added   int `json:"added"`
		Skipped int `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	// c2, c3 新增; c1 已存在被跳过
	if result.Added != 2 || result.Skipped != 1 {
		t.Fatalf("result = %+v", result)
	}
	assertDownloadExists(t, "c2")
	assertDownloadExists(t, "c3")
	// c1 详情未覆盖 (已在列表, 未被重取)
	if c, _ := comic_center.FindComicDownloadById("c1"); c.Title != "" {
		t.Errorf("c1 title should be untouched, got %q", c.Title)
	}

	// 幂等: 再次同步应全部跳过
	out2, _ := syncAutoDownloadFavorites("")
	var result2 struct {
		Added   int `json:"added"`
		Skipped int `json:"skipped"`
	}
	json.Unmarshal([]byte(out2), &result2)
	if result2.Added != 0 || result2.Skipped != 3 {
		t.Fatalf("second sync result = %+v", result2)
	}
}

func TestDownloadOneDedup(t *testing.T) {
	_ = setupSyncTest(t)

	// 第一次: 创建下载
	if err := downloadOne("d1"); err != nil {
		t.Fatal(err)
	}
	assertDownloadExists(t, "d1")

	// 第二次: 应幂等跳过, 不重复
	if err := downloadOne("d1"); err != nil {
		t.Fatal(err)
	}
	list, err := comic_center.AllDownloads()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, c := range *list {
		if c.ID == "d1" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("d1 appears %d times, want 1", count)
	}
}

func TestSyncFavoritesIfIdlePropertyOff(t *testing.T) {
	_ = setupSyncTest(t)
	folder, _ := local_favorite.CreateFolder("f")
	addFavorite(t, folder.ID, "off1")
	// 属性未开启 -> 不同步
	syncFavoritesIfIdle()
	if c, _ := comic_center.FindComicDownloadById("off1"); c != nil {
		t.Fatal("should not download when property off")
	}
}

func TestSyncFavoritesIfIdleCooldown(t *testing.T) {
	_ = setupSyncTest(t)
	properties.SaveProperty("autoDownloadOnFavorite", "true")
	folder, _ := local_favorite.CreateFolder("f")
	addFavorite(t, folder.ID, "co1")

	// 第一次触发同步
	syncFavoritesIfIdle()
	assertDownloadExists(t, "co1")

	// 移除下载, 冷却期内不应再次同步
	if err := comic_center.Deleting("co1"); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.TrueDelete("co1"); err != nil {
		t.Fatal(err)
	}
	addFavorite(t, folder.ID, "co2")
	syncFavoritesIfIdle()
	if c, _ := comic_center.FindComicDownloadById("co2"); c != nil {
		t.Fatal("cooldown should prevent immediate re-sync")
	}

	// 模拟 30 秒后
	favSyncMutex.Lock()
	lastFavSyncAt = time.Now().Add(-time.Second * 31)
	favSyncMutex.Unlock()
	syncFavoritesIfIdle()
	assertDownloadExists(t, "co2")
}

func TestSyncFavoritesIfIdleKeepsExisting(t *testing.T) {
	_ = setupSyncTest(t)
	properties.SaveProperty("autoDownloadOnFavorite", "true")
	folder, _ := local_favorite.CreateFolder("f")
	addFavorite(t, folder.ID, "keep1")
	// 已下载的不重复添加
	dc := comic_center.ComicDownload{}
	dc.ID = "keep1"
	if err := comic_center.CreateDownload(&dc, &[]comic_center.ComicDownloadEp{}); err != nil {
		t.Fatal(err)
	}
	// 首次同步: 全部已存在 -> 无新增
	out, _ := syncAutoDownloadFavorites("")
	var result struct {
		Added   int `json:"added"`
		Skipped int `json:"skipped"`
	}
	json.Unmarshal([]byte(out), &result)
	if result.Added != 0 || result.Skipped != 1 {
		t.Fatalf("result = %+v", result)
	}
}

// 在线收藏 (switchFavourite) 也应被同步补下载
func TestSyncOnlineFavourites(t *testing.T) {
	online := setupSyncTest(t)
	*online = append(*online, "of1", "of2")

	out, err := syncAutoDownloadFavorites("")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Added   int `json:"added"`
		Skipped int `json:"skipped"`
	}
	json.Unmarshal([]byte(out), &result)
	if result.Added != 2 || result.Skipped != 0 {
		t.Fatalf("result = %+v", result)
	}
	assertDownloadExists(t, "of1")
	assertDownloadExists(t, "of2")

	// 幂等
	out2, _ := syncAutoDownloadFavorites("")
	json.Unmarshal([]byte(out2), &result)
	if result.Added != 0 {
		t.Fatalf("second sync should add nothing, got %+v", result)
	}
}

// 本地 + 在线收藏混合, 重复的只算一次
func TestSyncMixedFavourites(t *testing.T) {
	online := setupSyncTest(t)
	folder, _ := local_favorite.CreateFolder("f")
	addFavorite(t, folder.ID, "mix1")       // 本地
	*online = append(*online, "mix1", "mix2") // 在线, 与本地重复

	out, _ := syncAutoDownloadFavorites("")
	var result struct {
		Added   int `json:"added"`
		Skipped int `json:"skipped"`
	}
	json.Unmarshal([]byte(out), &result)
	// mix1 + mix2 都是新下载; mix1 本地/在线重复出现只算一次
	if result.Added != 2 {
		t.Fatalf("result = %+v", result)
	}
	// 每本只下载一次
	for _, c := range []string{"mix1", "mix2"} {
		dl, _ := comic_center.FindComicDownloadById(c)
		if dl == nil {
			t.Fatalf("%s not downloaded", c)
		}
	}
	assertDownloadExists(t, "mix1")
	assertDownloadExists(t, "mix2")
}
