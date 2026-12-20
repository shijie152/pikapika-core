package comic_center

import (
	"os"
	"testing"
	"time"
)

// 每个用例独立临时目录, 隔离数据库
func newTestDB(t *testing.T) {
	dir, err := os.MkdirTemp("", "comic-center-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	InitDBConnect(dir)
}

func mustDownload(t *testing.T, id string, eps int) {
	t.Helper()
	comic := &ComicDownload{}
	comic.ID = id
	comic.Title = "漫画 " + id
	comic.SelectedEpCount = int32(eps)
	var epList []ComicDownloadEp
	for i := 0; i < eps; i++ {
		epList = append(epList, ComicDownloadEp{
			ComicId: id,
			ID:      id + "-ep" + string(rune('0'+i)),
			EpOrder: int32(i),
			Title:   "章节" + string(rune('0'+i)),
		})
	}
	if err := CreateDownload(comic, &epList); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadLifecycle(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c1", 2)

	// 创建后应在待下载列表
	need, err := AllNeedDownload()
	if err != nil {
		t.Fatal(err)
	}
	if len(need) != 1 || need[0].ID != "c1" {
		t.Fatalf("AllNeedDownload = %+v", need)
	}

	// 查重
	exist, err := FindComicDownloadById("c1")
	if err != nil || exist == nil {
		t.Fatalf("FindComicDownloadById = %v, %v", exist, err)
	}
	missing, err := FindComicDownloadById("no-such")
	if err != nil || missing != nil {
		t.Fatalf("FindComicDownloadById missing = %v, %v", missing, err)
	}

	// 章节1完成
	eps, err := ListDownloadEpByComicId("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("eps = %d", len(eps))
	}
	if err := EpSuccess("c1", eps[0].ID); err != nil {
		t.Fatal(err)
	}
	// 章节完成计数
	check := mustLoad(t, "c1")
	if check.DownloadEpCount != 1 {
		t.Fatalf("DownloadEpCount = %d, want 1", check.DownloadEpCount)
	}
	// 整本仍未完成 (还有一章)
	need2, _ := AllNeedDownload()
	if len(need2) != 1 {
		t.Fatalf("still need download, got %d", len(need2))
	}

	// 章节2完成 -> 整本完成
	if err := EpSuccess("c1", eps[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := DownloadSuccess("c1"); err != nil {
		t.Fatal(err)
	}
	done := mustLoad(t, "c1")
	if !done.DownloadFinished {
		t.Fatal("comic should be finished")
	}
	if done.DownloadFinishedTime.IsZero() {
		t.Fatal("finished time should be set")
	}
	// 完成后不再出现在待下载列表
	need3, _ := AllNeedDownload()
	if len(need3) != 0 {
		t.Fatalf("finished comic still in need list: %+v", need3)
	}
	// 全部下载列表包含已完成
	all, err := AllDownloads()
	if err != nil || len(*all) != 1 {
		t.Fatalf("AllDownloads = %+v, %v", all, err)
	}
}

func TestDownloadFailedAndReset(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c2", 1)

	if err := DownloadFailed("c2"); err != nil {
		t.Fatal(err)
	}
	// 失败的不进待下载列表
	need, _ := AllNeedDownload()
	if len(need) != 0 {
		t.Fatalf("failed comic should not be in need list: %+v", need)
	}
	// ResetAll 清掉失败标记后重新可下载
	if err := ResetAll(); err != nil {
		t.Fatal(err)
	}
	need, _ = AllNeedDownload()
	if len(need) != 1 {
		t.Fatalf("after reset, need %d, want 1", len(need))
	}
}

func TestVacuum(t *testing.T) {
	newTestDB(t)
	if err := VACUUM(); err != nil {
		t.Fatal(err)
	}
}

func TestPictureProgress(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c3", 1)
	eps, _ := ListDownloadEpByComicId("c3")
	ep := eps[0]
	// 写入图片
	pic := ComicDownloadPicture{
		ID:      "pic-1",
		ComicId: "c3",
		EpId:    ep.ID,
		EpOrder: 0,
	}
	if err := FetchPictures("c3", ep.ID, &[]ComicDownloadPicture{pic}); err != nil {
		t.Fatal(err)
	}
	pics, err := ListDownloadPictureByEpId(ep.ID)
	if err != nil || len(pics) != 1 {
		t.Fatalf("pics = %+v, %v", pics, err)
	}
	// 图片完成
	if err := PictureSuccess("c3", ep.ID, "pic-1", 1024, "png", 100, 200, "/tmp/a.png"); err != nil {
		t.Fatal(err)
	}
	check := mustLoad(t, "c3")
	if check.DownloadPictureCount != 1 {
		t.Fatalf("DownloadPictureCount = %d, want 1", check.DownloadPictureCount)
	}
}

func mustLoad(t *testing.T, id string) *ComicDownload {
	t.Helper()
	c, err := FindComicDownloadById(id)
	if err != nil || c == nil {
		t.Fatalf("load %s: %v", id, err)
	}
	return c
}

func TestDeletingComicFlow(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c4", 1)

	// 标记删除 -> DeletingComic 能取到 -> TrueDelete 物理删除
	if err := db.Model(&ComicDownload{}).Where("id = ?", "c4").Update("deleting", true).Error; err != nil {
		t.Fatal(err)
	}
	c, err := DeletingComic()
	if err != nil || c == nil || c.ID != "c4" {
		t.Fatalf("DeletingComic = %+v, %v", c, err)
	}
	if err := TrueDelete("c4"); err != nil {
		t.Fatal(err)
	}
	exist, _ := FindComicDownloadById("c4")
	if exist != nil {
		t.Fatal("comic should be physically deleted")
	}
	// 删除后剩余列表为空
	all, _ := AllDownloads()
	if len(*all) != 0 {
		t.Fatalf("AllDownloads = %+v", all)
	}
}

func TestDownloadFinishedTimePrecision(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c5", 0)
	if err := DownloadSuccess("c5"); err != nil {
		t.Fatal(err)
	}
	c := mustLoad(t, "c5")
	if !c.DownloadFinished {
		t.Fatal("not finished")
	}
	if time.Since(c.DownloadFinishedTime) > time.Minute {
		t.Fatalf("finished time too old: %v", c.DownloadFinishedTime)
	}
}

// ---------- 下载队列补充 ----------

func TestAddDownloadRestartAndCount(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c6", 2)
	// 完成
	if err := DownloadSuccess("c6"); err != nil {
		t.Fatal(err)
	}
	// 追加章节重新下载: 计数累加 + 完成标记重置
	add := &ComicDownload{}
	add.ID = "c6"
	add.Title = "漫画 c6 更新"
	extra := []ComicDownloadEp{
		{ComicId: "c6", ID: "c6-ep2", EpOrder: 2, Title: "新章节"},
	}
	if err := AddDownload(add, &extra); err != nil {
		t.Fatal(err)
	}
	check := mustLoad(t, "c6")
	if check.DownloadFinished {
		t.Fatal("AddDownload should reset download_finished")
	}
	if check.Title != "漫画 c6 更新" {
		t.Fatalf("title = %q", check.Title)
	}
	// eps_count = selected_ep_count(2) + 新增(1) = 3
	if check.EpsCount != 3 {
		t.Fatalf("EpsCount = %d, want 3", check.EpsCount)
	}
	eps, _ := ListDownloadEpByComicId("c6")
	if len(eps) != 3 {
		t.Fatalf("eps = %d, want 3", len(eps))
	}
}

func TestDownloadQueuePriorities(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "q1", 1)
	mustDownload(t, "q2", 1)
	// q2 失败 -> 不进队列
	DownloadFailed("q2")
	// q3 暂停 -> 不进队列
	mustDownload(t, "q3", 1)
	if err := db.Model(&ComicDownload{}).Where("id = ?", "q3").Update("pause", true).Error; err != nil {
		t.Fatal(err)
	}
	// q4 删除标记 -> 不进队列
	mustDownload(t, "q4", 1)
	Deleting("q4")

	need, _ := AllNeedDownload()
	if len(need) != 1 || need[0].ID != "q1" {
		t.Fatalf("AllNeedDownload = %+v", need)
	}
	// LoadFirstNeedDownload 同样只取 q1
	first, _ := LoadFirstNeedDownload()
	if first == nil || first.ID != "q1" {
		t.Fatalf("LoadFirstNeedDownload = %+v", first)
	}
	// 空队列 (全部失败)
	DownloadFailed("q1")
	if f, _ := LoadFirstNeedDownload(); f != nil {
		t.Fatalf("expected nil, got %+v", f)
	}
}

func TestEpAndPictureQueues(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c7", 2)
	// FetchedPictures 未抓取的不出现在图片下载队列
	if ep, _ := LoadFirstNeedDownloadEp("c7"); ep != nil {
		t.Fatalf("ep without fetched pictures should not load, got %+v", ep)
	}
	// 标记抓取后出现
	if err := db.Model(&ComicDownloadEp{}).Where("comic_id = ?", "c7").Update("fetched_pictures", true).Error; err != nil {
		t.Fatal(err)
	}
	ep, _ := LoadFirstNeedDownloadEp("c7")
	if ep == nil || ep.EpOrder != 0 {
		t.Fatalf("LoadFirstNeedDownloadEp = %+v", ep)
	}
	// 图片写入
	pics := []ComicDownloadPicture{
		{ID: "p1", ComicId: "c7", EpId: ep.ID, EpOrder: 0},
		{ID: "p2", ComicId: "c7", EpId: ep.ID, EpOrder: 0},
	}
	if err := FetchPictures("c7", ep.ID, &pics); err != nil {
		t.Fatal(err)
	}
	// RankInEp 递增
	loaded, _ := ListDownloadPictureByEpId(ep.ID)
	if len(loaded) != 2 || loaded[0].RankInEp != 1 || loaded[1].RankInEp != 2 {
		t.Fatalf("rank mismatch: %+v", loaded)
	}
	// LoadNeedDownloadPictures 限制条数
	needPics, _ := LoadNeedDownloadPictures(ep.ID, 1)
	if len(*needPics) != 1 {
		t.Fatalf("limit failed: %d", len(*needPics))
	}
	// 完成一张后只剩另一张
	PictureSuccess("c7", ep.ID, "p1", 10, "png", 1, 1, "/x.png")
	needPics, _ = LoadNeedDownloadPictures(ep.ID, 10)
	if len(*needPics) != 1 || (*needPics)[0].ID != "p2" {
		t.Fatalf("after one done: %+v", needPics)
	}
	// 失败一张不进队列
	PictureFailed("p2")
	needPics, _ = LoadNeedDownloadPictures(ep.ID, 10)
	if len(*needPics) != 0 {
		t.Fatalf("failed pic in queue: %+v", needPics)
	}
	// FindDownloadPictureByOrder 按序号查找
	found, err := FindDownloadPictureByOrder("c7", 0, 1)
	if err != nil || found.ID != "p1" {
		t.Fatalf("FindDownloadPictureByOrder = %+v, %v", found, err)
	}
}

func TestEpFailed(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c8", 1)
	eps, _ := ListDownloadEpByComicId("c8")
	EpFailed(eps[0].ID)
	if ep, _ := LoadFirstNeedDownloadEp("c8"); ep != nil {
		t.Fatalf("failed ep in queue: %+v", ep)
	}
}

func TestUpdateDownloadLogo(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c9", 0)
	if err := UpdateDownloadLogo("c9", 1234, "png", 100, 200, "c9/logo"); err != nil {
		t.Fatal(err)
	}
	c := mustLoad(t, "c9")
	if c.ThumbFileSize != 1234 || c.ThumbFormat != "png" ||
		c.ThumbWidth != 100 || c.ThumbHeight != 200 || c.ThumbLocalPath != "c9/logo" {
		t.Fatalf("logo = %+v", c)
	}
}

func TestDownloadInfo(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "c10", 0)
	if d, _ := DownloadInfo("c10"); d == nil {
		t.Fatal("DownloadInfo should find")
	}
	if d, _ := DownloadInfo("nope"); d != nil {
		t.Fatal("DownloadInfo missing should be nil")
	}
}

// ---------- 浏览记录 ----------

func mustView(t *testing.T, id string, title string) {
	t.Helper()
	v := &ComicView{}
	v.ID = id
	v.Title = title
	v.LastViewTime = time.Now()
	if err := ViewComicUpdateInfo(v); err != nil {
		t.Fatal(err)
	}
}

func TestViewLogLifecycle(t *testing.T) {
	newTestDB(t)
	mustView(t, "v1", "看过1")
	mustView(t, "v2", "看过2")

	// LoadViewLog
	v, _ := LoadViewLog("v1")
	if v == nil || v.Title != "看过1" {
		t.Fatalf("LoadViewLog = %+v", v)
	}
	if v, _ := LoadViewLog("missing"); v != nil {
		t.Fatal("missing view should be nil")
	}
	// AllViewLogs 时间倒序
	all, _ := AllViewLogs()
	if len(all) != 2 {
		t.Fatalf("AllViewLogs = %d", len(all))
	}
	// ViewComic 更新浏览时间
	old := v.LastViewTime
	time.Sleep(10 * time.Millisecond)
	if err := ViewComic("v1"); err != nil {
		t.Fatal(err)
	}
	v2, _ := LoadViewLog("v1")
	if !v2.LastViewTime.After(old) {
		t.Fatal("ViewComic should update last_view_time")
	}
	// ViewEpAndPicture 更新阅读位置
	if err := ViewEpAndPicture("v1", 3, "第3话", 7); err != nil {
		t.Fatal(err)
	}
	v3, _ := LoadViewLog("v1")
	if v3.LastViewEpOrder != 3 || v3.LastViewEpTitle != "第3话" || v3.LastViewPictureRank != 7 {
		t.Fatalf("view pos = %+v", v3)
	}
	// 收藏/点赞状态
	if err := ViewComicUpdateFavourite("v1", true); err != nil {
		t.Fatal(err)
	}
	if err := ViewComicUpdateLike("v1", true); err != nil {
		t.Fatal(err)
	}
	v4, _ := LoadViewLog("v1")
	if !v4.IsFavourite || !v4.IsLiked {
		t.Fatalf("fav/like = %+v", v4)
	}
	// ViewLogPage 分页
	page, _ := ViewLogPage(0, 1)
	if len(*page) != 1 {
		t.Fatalf("ViewLogPage = %d", len(*page))
	}
	// ViewedList
	list := ViewedList([]string{"v1", "v2", "missing"})
	if len(list) != 2 {
		t.Fatalf("ViewedList = %d", len(list))
	}
	// DeleteViewLog
	DeleteViewLog("v1")
	if v, _ := LoadViewLog("v1"); v != nil {
		t.Fatal("deleted view still exists")
	}
	// ClearAllViewLog
	ClearAllViewLog()
	all, _ = AllViewLogs()
	if len(all) != 0 {
		t.Fatalf("after clear = %d", len(all))
	}
}

func TestMergeViewLog(t *testing.T) {
	newTestDB(t)
	old := &ComicView{}
	old.ID = "m1"
	old.Title = "旧"
	old.LastViewTime = time.Now().Add(-time.Hour)
	if err := MergeViewLog(old); err != nil {
		t.Fatal(err)
	}
	// 更新的记录覆盖
	newer := &ComicView{}
	newer.ID = "m1"
	newer.Title = "新"
	newer.LastViewTime = time.Now()
	if err := MergeViewLog(newer); err != nil {
		t.Fatal(err)
	}
	v, _ := LoadViewLog("m1")
	if v.Title != "新" {
		t.Fatalf("merge newer failed: %+v", v)
	}
	// 更旧的记录不覆盖
	stale := &ComicView{}
	stale.ID = "m1"
	stale.Title = "过期"
	stale.LastViewTime = time.Now().Add(-2 * time.Hour)
	if err := MergeViewLog(stale); err != nil {
		t.Fatal(err)
	}
	v, _ = LoadViewLog("m1")
	if v.Title != "新" {
		t.Fatalf("stale overwrote: %+v", v)
	}
}

func TestReadViewLogsFromFile(t *testing.T) {
	dir, err := os.MkdirTemp("", "view-file-test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	InitDBConnect(dir)
	mustView(t, "f1", "文件漫画")
	views, err := ReadViewLogsFromFile(dir + "/comic_center.db")
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].ID != "f1" {
		t.Fatalf("ReadViewLogsFromFile = %+v", views)
	}
}

// ---------- 远程图片缓存 ----------

func TestRemoteImageCache(t *testing.T) {
	newTestDB(t)
	// 保存 + upsert
	img := &RemoteImage{FileServer: "s1", Path: "/a.png", FileSize: 100, Format: "png"}
	if err := SaveRemoteImage(img); err != nil {
		t.Fatal(err)
	}
	found := FindRemoteImage("s1", "/a.png")
	if found == nil || found.FileSize != 100 {
		t.Fatalf("find = %+v", found)
	}
	// upsert 更新
	img2 := &RemoteImage{FileServer: "s1", Path: "/a.png", FileSize: 999, Format: "png"}
	if err := SaveRemoteImage(img2); err != nil {
		t.Fatal(err)
	}
	found = FindRemoteImage("s1", "/a.png")
	if found.FileSize != 999 {
		t.Fatalf("upsert failed: %+v", found)
	}
	// 未找到返回 nil
	if FindRemoteImage("s1", "/nope.png") != nil {
		t.Fatal("missing should be nil")
	}
	// UpdateTimeCacheImageTime
	UpdateTimeCacheImageTime(found.ID)
	// EarliestRemoteImage 按时间找旧缓存
	old := &RemoteImage{FileServer: "s2", Path: "/old.png", FileSize: 1}
	if err := SaveRemoteImage(old); err != nil {
		t.Fatal(err)
	}
	// 把 updated_at 改成过去时间, 才能被 EarliestRemoteImage 找到
	past := time.Now().Add(-2 * time.Hour)
	if err := db.Model(&RemoteImage{}).Where("file_server = ? AND path = ?", "s2", "/old.png").
		Updates(map[string]interface{}{"updated_at": past}).Error; err != nil {
		t.Fatal(err)
	}
	earliest, err := EarliestRemoteImage(time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(earliest) != 1 || earliest[0].Path != "/old.png" {
		t.Fatalf("EarliestRemoteImage = %+v", earliest)
	}
	// DeleteRemoteImages 批量删
	if err := DeleteRemoteImages(earliest); err != nil {
		t.Fatal(err)
	}
	if FindRemoteImage("s2", "/old.png") != nil {
		t.Fatal("deleted image still exists")
	}
	// 空列表不报错
	if err := DeleteRemoteImages(nil); err != nil {
		t.Fatal(err)
	}
	// RemoveAllRemoteImage
	if err := RemoveAllRemoteImage(); err != nil {
		t.Fatal(err)
	}
	if FindRemoteImage("s1", "/a.png") != nil {
		t.Fatal("RemoveAll failed")
	}
}

// ---------- 订阅 ----------

func TestSubscribeLifecycle(t *testing.T) {
	newTestDB(t)
	sub := &ComicSubscribe{ID: "s1", Title: "订阅1", EpsCount: 5}
	if err := Subscribe(sub); err != nil {
		t.Fatal(err)
	}
	// 首次订阅 NewEpCount = 0
	got, _ := LoadSubscribe("s1")
	if got.NewEpCount != 0 || got.Title != "订阅1" {
		t.Fatalf("first subscribe = %+v", got)
	}
	// 再次订阅章节增加 -> NewEpCount = 差
	sub2 := &ComicSubscribe{ID: "s1", Title: "订阅1", EpsCount: 8}
	if err := Subscribe(sub2); err != nil {
		t.Fatal(err)
	}
	got, _ = LoadSubscribe("s1")
	if got.NewEpCount != 3 {
		t.Fatalf("NewEpCount = %d, want 3", got.NewEpCount)
	}
	if got.SubscribeTime != got.CreatedAt {
		t.Fatal("SubscribeTime should keep original")
	}
	// 章节减少不产生负数
	sub3 := &ComicSubscribe{ID: "s1", Title: "订阅1", EpsCount: 2}
	if err := Subscribe(sub3); err != nil {
		t.Fatal(err)
	}
	got, _ = LoadSubscribe("s1")
	if got.NewEpCount != 0 {
		t.Fatalf("decrease NewEpCount = %d, want 0", got.NewEpCount)
	}
	// AllSubscribes
	all, _ := AllSubscribes()
	if len(all) != 1 {
		t.Fatalf("AllSubscribes = %d", len(all))
	}
	// LoadSubscribe 未找到
	if s, _ := LoadSubscribe("missing"); s != nil {
		t.Fatal("missing subscribe should be nil")
	}
	// Unsubscribe
	if err := Unsubscribe("s1"); err != nil {
		t.Fatal(err)
	}
	if s, _ := LoadSubscribe("s1"); s != nil {
		t.Fatal("unsubscribed still exists")
	}
	// RemoveAllSubscribes
	if err := Subscribe(&ComicSubscribe{ID: "s2", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAllSubscribes(); err != nil {
		t.Fatal(err)
	}
	all, _ = AllSubscribes()
	if len(all) != 0 {
		t.Fatalf("after remove all = %d", len(all))
	}
}

// ---------- 下载移动 ----------

func TestMoveDownloadToFolder(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "m1", 0)
	mustDownload(t, "m2", 0)
	if err := MoveDownloadToFolder([]string{"m1", "m2"}, "我的分类"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m2"} {
		c := mustLoad(t, id)
		if c.CustomFolder != "我的分类" {
			t.Fatalf("%s folder = %q", id, c.CustomFolder)
		}
	}
	// 未指定的不移动
	mustDownload(t, "m3", 0)
	if err := MoveDownloadToFolder([]string{"m1"}, "x"); err != nil {
		t.Fatal(err)
	}
	if c := mustLoad(t, "m2"); c.CustomFolder != "我的分类" {
		t.Fatalf("m2 should keep old folder: %q", c.CustomFolder)
	}
}

func TestDownloadComicIndexes(t *testing.T) {
	dir := t.TempDir()
	InitDBConnect(dir)
	// 模拟旧库只有章节表的 comic_id 索引。
	if err := db.Exec("DROP INDEX IF EXISTS idx_download_picture_comic_id").Error; err != nil {
		t.Fatal(err)
	}
	InitDBConnect(dir)
	for _, table := range []string{"comic_download_eps", "comic_download_pictures"} {
		var count int
		err := db.Raw(`SELECT count(*) FROM pragma_index_list(?) AS idx
			JOIN pragma_index_info(idx.name) AS col WHERE col.name = 'comic_id'`, table).Scan(&count).Error
		if err != nil || count != 1 {
			t.Errorf("%s comic_id indexes = %d, err=%v", table, count, err)
		}
	}
}

func TestSyncPreservesReadingTimeAndPosition(t *testing.T) {
	newTestDB(t)
	first := time.Now().UTC().Add(-time.Hour)
	var v ComicView
	v.ID = "progress"
	v.LastViewTime = first
	v.LastViewEpOrder = 1
	v.LastViewPictureRank = 18
	if err := MergeViewLog(&v); err != nil {
		t.Fatal(err)
	}
	got, err := LoadViewLog(v.ID)
	if err != nil || !got.LastViewTime.Equal(first) {
		t.Fatal("sync changed the reading time")
	}
	v.LastViewTime = first.Add(time.Minute)
	v.LastViewEpOrder = 2
	v.LastViewEpTitle = "second"
	v.LastViewPictureRank = 0
	if err := MergeViewLog(&v); err != nil {
		t.Fatal(err)
	}
	got, err = LoadViewLog(v.ID)
	if err != nil || got.LastViewEpOrder != 2 || got.LastViewEpTitle != "second" || got.LastViewPictureRank != 0 || !got.LastViewTime.Equal(v.LastViewTime) {
		t.Fatal("sync lost the new position")
	}
}
