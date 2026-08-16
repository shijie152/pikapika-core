package pikapika

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pikapika/pikapika/database/comic_center"
)

// 浏览记录文件的导出/合并 (纯文件 + DB 逻辑)

func TestExportMergeHistoriesFile(t *testing.T) {
	setupDataTest(t)
	// 造两条浏览记录
	mustViewData(t, "h1", "历史1", time.Now().Add(-time.Hour))
	mustViewData(t, "h2", "历史2", time.Now())

	// 导出
	file := filepath.Join(t.TempDir(), "pk.histories")
	if err := exportHistoriesToFile(file); err != nil {
		t.Fatal(err)
	}
	buff, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var views []comic_center.ComicView
	if err := json.Unmarshal(buff, &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("exported = %d", len(views))
	}

	// 新库合并: 先清空, 再从文件合并
	comic_center.ClearAllViewLog()
	if err := mergeHistoriesFromFile(file); err != nil {
		t.Fatal(err)
	}
	all, _ := comic_center.AllViewLogs()
	if len(all) != 2 {
		t.Fatalf("merged = %d", len(all))
	}

	// 合并冲突: 新库有更新的记录, 合并后保留新时间
	newer := comic_center.ComicView{}
	newer.ID = "h1"
	newer.Title = "历史1(更新)"
	newer.LastViewTime = time.Now().Add(time.Hour)
	if err := comic_center.ViewComicUpdateInfo(&newer); err != nil {
		t.Fatal(err)
	}
	if err := mergeHistoriesFromFile(file); err != nil {
		t.Fatal(err)
	}
	got, _ := comic_center.LoadViewLog("h1")
	if got.Title != "历史1(更新)" {
		t.Fatalf("newer should win: %q", got.Title)
	}

	// 不存在的文件报错
	if err := mergeHistoriesFromFile(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("missing file should error")
	}
}

// mergeHistoriesFromLocal: 从指定目录读取 pk.histories
func TestMergeHistoriesFromLocal(t *testing.T) {
	setupDataTest(t)
	dir := t.TempDir()
	// 目录里没有文件报错
	if err := mergeHistoriesFromLocal(dir); err == nil {
		t.Fatal("missing pk.histories should error")
	}
	// 有文件则合并
	mustViewData(t, "hl1", "本地历史", time.Now())
	file := filepath.Join(dir, "pk.histories")
	if err := exportHistoriesToFile(file); err != nil {
		t.Fatal(err)
	}
	comic_center.ClearAllViewLog()
	if err := mergeHistoriesFromLocal(dir); err != nil {
		t.Fatal(err)
	}
	all, _ := comic_center.AllViewLogs()
	if len(all) != 1 || all[0].ID != "hl1" {
		t.Fatalf("merged = %+v", all)
	}
}

// viewComic: mock 网络 + 数据落库
func TestViewComicData(t *testing.T) {
	_ = setupSyncTest(t)
	if err := viewComic("vc1"); err != nil {
		t.Fatal(err)
	}
	v, err := comic_center.LoadViewLog("vc1")
	if err != nil || v == nil {
		t.Fatalf("view = %+v, %v", v, err)
	}
	if v.ID != "vc1" || v.Title != "漫画vc1" {
		t.Fatalf("view = %+v", v)
	}
	if v.PagesCount != 100 || v.EpsCount != 2 {
		t.Fatalf("counts = %+v", v)
	}
	if v.AllowDownload != true || v.ViewsCount != 5 || v.CommentsCount != 3 {
		t.Fatalf("flags = %+v", v)
	}
	// 再次查看 (幂等, 更新不报错)
	if err := viewComic("vc1"); err != nil {
		t.Fatal(err)
	}
}

func mustViewData(t *testing.T, id string, title string, last time.Time) {
	t.Helper()
	v := comic_center.ComicView{}
	v.ID = id
	v.Title = title
	v.LastViewTime = last
	if err := comic_center.ViewComicUpdateInfo(&v); err != nil {
		t.Fatal(err)
	}
}
