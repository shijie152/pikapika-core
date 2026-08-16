package pikapika

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"pikapika/pikapika/database/local_favorite"
	"pikapika/pikapika/database/properties"
)

// 主包测试: 初始化属性 + 本地收藏库 (临时目录)
func setupMainTest(t *testing.T) {
	dir, err := os.MkdirTemp("", "main-pkg-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	properties.InitDBConnect(dir)
	local_favorite.InitDBConnect(dir)
}

// ---------- 数字逻辑: 下载线程数 / 并发漫画数解析 ----------

func TestLoadDownloadThreadCount(t *testing.T) {
	setupMainTest(t)
	// 默认值
	if c := loadDownloadThreadCount(); c != 2 {
		t.Fatalf("default = %d, want 2", c)
	}
	// 正常值
	properties.SaveProperty("downloadThreadCount", "4")
	if c := loadDownloadThreadCount(); c != 4 {
		t.Fatalf("loaded = %d, want 4", c)
	}
	// 非法字符串 -> 兜底 1
	properties.SaveProperty("downloadThreadCount", "abc")
	if c := loadDownloadThreadCount(); c != 1 {
		t.Fatalf("invalid = %d, want 1", c)
	}
}

func TestLoadDownloadComicCount(t *testing.T) {
	setupMainTest(t)
	// 默认值
	if c := loadDownloadComicCount(); c != 1 {
		t.Fatalf("default = %d, want 1", c)
	}
	properties.SaveProperty("downloadComicCount", "3")
	if c := loadDownloadComicCount(); c != 3 {
		t.Fatalf("loaded = %d, want 3", c)
	}
	// 非法值兜底
	properties.SaveProperty("downloadComicCount", "x")
	if c := loadDownloadComicCount(); c != 1 {
		t.Fatalf("invalid = %d, want 1", c)
	}
}

func TestSaveDownloadThreadCount(t *testing.T) {
	setupMainTest(t)
	saveDownloadThreadCount(6)
	if v, _ := properties.LoadProperty("downloadThreadCount", ""); v != "6" {
		t.Fatalf("saved = %q", v)
	}
	if downloadThreadCount != 6 {
		t.Fatalf("global = %d", downloadThreadCount)
	}
	if !downloadRestart {
		t.Fatal("saveDownloadThreadCount should set downloadRestart")
	}
	downloadRestart = false // 还原全局状态
}

// ---------- 本地收藏 flatInvoke 包装 ----------

func TestLocalFavoriteWrappers(t *testing.T) {
	setupMainTest(t)

	// 创建文件夹
	out, err := createLocalFavoriteFolder("书单")
	if err != nil {
		t.Fatal(err)
	}
	var folder local_favorite.LocalFavoriteFolder
	if err := json.Unmarshal([]byte(out), &folder); err != nil {
		t.Fatal(err)
	}
	if folder.Name != "书单" || folder.ID == "" {
		t.Fatalf("folder = %+v", folder)
	}

	// 列表 + 计数
	if out, _ := listLocalFavoriteFolders(); len(out) == 0 {
		t.Fatal("list should have folder")
	}
	if out, _ := allCustomFolders(); out == "[]" {
		t.Fatal("custom folders should not be empty")
	}
	if out, _ := countLocalFavoriteFolders(); out != "1" {
		t.Fatalf("count = %s", out)
	}
	if out, _ := getLocalFavoriteFolder(folder.ID); out == "" {
		t.Fatal("get folder failed")
	}

	// 添加漫画
	if err := addLocalFavoriteComic(`{"comicId":"lf1","folderId":"` + folder.ID + `","info":"{}"}`); err != nil {
		t.Fatal(err)
	}
	// 列表
	out, _ = listLocalFavoriteComics(`{"folderId":"` + folder.ID + `"}`)
	var comics []local_favorite.LocalFavoriteComic
	if err := json.Unmarshal([]byte(out), &comics); err != nil {
		t.Fatal(err)
	}
	if len(comics) != 1 || comics[0].ComicId != "lf1" {
		t.Fatalf("comics = %+v", comics)
	}
	// 全量
	if out, _ := listAllLocalFavoriteComics(); out == "[]" {
		t.Fatal("all comics should not be empty")
	}

	// 移动漫画
	if err := moveLocalFavoriteComics(`{"comicIds":["lf1"],"folderId":"` + folder.ID + `"}`); err != nil {
		t.Fatal(err)
	}

	// 删除漫画
	if err := removeLocalFavoriteComic("lf1"); err != nil {
		t.Fatal(err)
	}
	out, _ = listAllLocalFavoriteComics()
	if out != "[]" {
		t.Fatalf("after remove = %s", out)
	}

	// 更新文件夹
	folder.Name = "改名"
	if err := updateLocalFavoriteFolder(`{"id":"` + folder.ID + `","name":"改名"}`); err != nil {
		t.Fatal(err)
	}
	out2, _ := getLocalFavoriteFolder(folder.ID)
	if !strings.Contains(out2, "改名") {
		t.Fatalf("updated folder = %s", out2)
	}

	// 删除文件夹
	if err := deleteLocalFavoriteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	if out, _ := countLocalFavoriteFolders(); out != "0" {
		t.Fatalf("after delete folder, count = %s", out)
	}
}
