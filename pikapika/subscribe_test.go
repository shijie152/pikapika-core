package pikapika

import (
	"encoding/json"
	"testing"

	"pikapika/pikapika/database/comic_center"

	source "github.com/niuhuan/pica-go"
)

// comicInfoToSubscribe 纯 DTO 映射
func TestComicInfoToSubscribe(t *testing.T) {
	comic := &source.ComicInfo{
		ComicSimple: source.ComicSimple{
			Id:         "sub-id",
			Title:      "订阅漫画",
			Author:     "作者",
			PagesCount: 50,
			EpsCount:   7,
			Finished:   false,
			Categories: []string{"a"},
			Thumb: source.Image{
				OriginalName: "t.png",
				FileServer:   "https://fs.example",
				Path:         "/t.png",
			},
			LikesCount: 3,
		},
		Description:   "描述",
		ChineseTeam:   "汉化组",
		Tags:          []string{"t1", "t2"},
		AllowDownload: true,
		ViewsCount:    10,
		IsFavourite:   false,
		IsLiked:       true,
		CommentsCount: 2,
	}
	sub := comicInfoToSubscribe(comic)
	if sub.ID != "sub-id" || sub.Title != "订阅漫画" || sub.Author != "作者" {
		t.Fatalf("basic = %+v", sub)
	}
	if sub.PagesCount != 50 || sub.EpsCount != 7 || sub.LikesCount != 3 {
		t.Fatalf("counts = %+v", sub)
	}
	if sub.AllowDownload != true || sub.ViewsCount != 10 || sub.CommentsCount != 2 {
		t.Fatalf("flags = %+v", sub)
	}
	if !sub.IsLiked || sub.IsFavourite {
		t.Fatalf("liked/fav = %+v", sub)
	}
	if sub.ThumbOriginalName != "t.png" || sub.ThumbFileServer != "https://fs.example" || sub.ThumbPath != "/t.png" {
		t.Fatalf("thumb = %+v", sub)
	}
	var cats []string
	json.Unmarshal([]byte(sub.Categories), &cats)
	if len(cats) != 1 || cats[0] != "a" {
		t.Fatalf("categories = %v", cats)
	}
	var tags []string
	json.Unmarshal([]byte(sub.Tags), &tags)
	if len(tags) != 2 {
		t.Fatalf("tags = %v", tags)
	}
}

// subscribe 包装层 (纯 DB 操作, 不触网)
func TestSubscribeWrappers(t *testing.T) {
	setupDataTest(t)

	// 添加订阅 (走 addSubscribed 会触网, 直接调包装的数据函数)
	sub := &comic_center.ComicSubscribe{ID: "sw1", Title: "订阅1", EpsCount: 3}
	if err := comic_center.Subscribe(sub); err != nil {
		t.Fatal(err)
	}
	// allSubscribed
	out, err := allSubscribed()
	if err != nil {
		t.Fatal(err)
	}
	var subs []comic_center.ComicSubscribe
	json.Unmarshal([]byte(out), &subs)
	if len(subs) != 1 || subs[0].ID != "sw1" {
		t.Fatalf("all = %+v", subs)
	}
	// loadSubscribed
	out, err = loadSubscribed("sw1")
	if err != nil {
		t.Fatal(err)
	}
	var one comic_center.ComicSubscribe
	json.Unmarshal([]byte(out), &one)
	if one.Title != "订阅1" {
		t.Fatalf("load = %+v", one)
	}
	// 未订阅返回空串 (loadSubscribed 实现: LoadSubscribe 出错返回 "")
	if out, _ := loadSubscribed("missing"); out != "" {
		t.Fatalf("missing = %q", out)
	}
	// removeSubscribed
	if err := removeSubscribed("sw1"); err != nil {
		t.Fatal(err)
	}
	if out, _ := allSubscribed(); out != "[]" {
		t.Fatalf("after remove = %s", out)
	}
	// removeAllSubscribed
	if err := comic_center.Subscribe(&comic_center.ComicSubscribe{ID: "sw2", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := removeAllSubscribed(); err != nil {
		t.Fatal(err)
	}
	if out, _ := allSubscribed(); out != "[]" {
		t.Fatalf("after remove all = %s", out)
	}
}

// updateSubscribesAll 数据更新: 新章节计数逻辑 (mock 网络)
func TestUpdateSubscribesAll(t *testing.T) {
	_ = setupSyncTest(t)
	// 已有订阅, epsCount=2
	sub := &comic_center.ComicSubscribe{ID: "up1", Title: "订阅", EpsCount: 2}
	if err := comic_center.Subscribe(sub); err != nil {
		t.Fatal(err)
	}
	// mock 的 /comics/up1 详情返回 epsCount=2 (见 setupSyncTest)
	if err := updateSubscribesAll(true); err != nil {
		t.Fatal(err)
	}
	got, _ := comic_center.LoadSubscribe("up1")
	if got.NewEpCount != 0 {
		t.Fatalf("same eps NewEpCount = %d, want 0", got.NewEpCount)
	}
	// SubscribeTime 首次创建被置为 now, 更新后应保留原值
	if got.SubscribeTime.IsZero() {
		t.Fatal("SubscribeTime should be set")
	}
	preserved := got.SubscribeTime
	// 再次更新, SubscribeTime 应不变
	if err := updateSubscribesAll(true); err != nil {
		t.Fatal(err)
	}
	got2, _ := comic_center.LoadSubscribe("up1")
	if !got2.SubscribeTime.Equal(preserved) {
		t.Fatalf("SubscribeTime changed: %v -> %v", preserved, got2.SubscribeTime)
	}
}
