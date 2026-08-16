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
