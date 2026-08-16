package pikapika

import (
	"testing"

	"pikapika/pikapika/database/comic_center"
)

// 导出数据加载: 校验逻辑 (未完成拒绝)

func TestLoadComicExportData(t *testing.T) {
	setupDataTest(t)
	// 不存在
	if _, _, err := loadComicExportData("nope", true); err == nil {
		t.Fatal("missing should error")
	}
	// 未完成 + requireFinished -> 拒绝
	mustDl(t, "ex1")
	if _, _, err := loadComicExportData("ex1", true); err == nil {
		t.Fatal("unfinished should be rejected when requireFinished")
	}
	// 未完成 + 不要求 -> 允许
	comic, eps, err := loadComicExportData("ex1", false)
	if err != nil {
		t.Fatal(err)
	}
	if comic.ID != "ex1" || len(eps) != 1 {
		t.Fatalf("comic = %+v, eps = %d", comic, len(eps))
	}
	// 完成 + requireFinished -> 允许
	if err := comic_center.DownloadSuccess("ex1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadComicExportData("ex1", true); err != nil {
		t.Fatal(err)
	}
}

// buildJsonComicDownload: 数据结构组装 (漫画 + 章节 + 图片路径)

func TestBuildJsonComicDownload(t *testing.T) {
	setupDataTest(t)
	mustDl(t, "bj1")
	// 加图片
	eps, _ := comic_center.ListDownloadEpByComicId("bj1")
	pics := []comic_center.ComicDownloadPicture{
		{ID: "bj1-p1", ComicId: "bj1", EpId: eps[0].ID, EpOrder: 0},
		{ID: "bj1-p2", ComicId: "bj1", EpId: eps[0].ID, EpOrder: 0},
	}
	if err := comic_center.FetchPictures("bj1", eps[0].ID, &pics); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.DownloadSuccess("bj1"); err != nil {
		t.Fatal(err)
	}

	jsonComic, err := buildJsonComicDownload("bj1", true)
	if err != nil {
		t.Fatal(err)
	}
	if jsonComic.ComicDownload.ID != "bj1" {
		t.Fatalf("comic = %+v", jsonComic.ComicDownload)
	}
	if len(jsonComic.EpList) != 1 {
		t.Fatalf("eps = %d", len(jsonComic.EpList))
	}
	ep := jsonComic.EpList[0]
	if len(ep.PictureList) != 2 {
		t.Fatalf("pictures = %d", len(ep.PictureList))
	}
	// 图片导出路径格式: pictures/0000_0001
	if ep.PictureList[0].SrcPath != "pictures/0000_0001" {
		t.Fatalf("srcPath = %q", ep.PictureList[0].SrcPath)
	}
	if ep.PictureList[1].SrcPath != "pictures/0000_0002" {
		t.Fatalf("srcPath2 = %q", ep.PictureList[1].SrcPath)
	}
	// 未完成时不满足 requireFinished
	comic_center.DownloadSuccess("bj1")
	unfinished := &comic_center.ComicDownload{}
	unfinished.ID = "bj2"
	if err := comic_center.CreateDownload(unfinished, &[]comic_center.ComicDownloadEp{}); err != nil {
		t.Fatal(err)
	}
	if _, err := buildJsonComicDownload("bj2", true); err == nil {
		t.Fatal("unfinished download should be rejected")
	}
	// requireFinished=false 允许未完成
	if _, err := buildJsonComicDownload("bj2", false); err != nil {
		t.Fatal(err)
	}
}
