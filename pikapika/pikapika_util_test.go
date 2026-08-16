package pikapika

import (
	"encoding/json"
	"errors"
	"testing"

	source "github.com/niuhuan/pica-go"
)

func TestTruncateStr(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"short", 5, "short"},
		{"longer-than-5", 5, "longe..."},
		{"", 0, ""},
	}
	for _, c := range cases {
		if got := truncateStr(c.in, c.n); got != c.want {
			t.Errorf("truncateStr(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestAliasFormat(t *testing.T) {
	cases := map[string]string{
		"jpeg": "jpg",
		"jpg":  "jpg",
		"png":  "png",
		"gif":  "gif",
		"webp": "webp",
		"":     "",
	}
	for in, want := range cases {
		if got := aliasFormat(in); got != want {
			t.Errorf("aliasFormat(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestComicInfoToDownload(t *testing.T) {
	comic := &source.ComicInfo{
		ComicSimple: source.ComicSimple{
			Id:         "comic-id-1",
			Title:      "测试漫画",
			Author:     "作者",
			PagesCount: 100,
			EpsCount:   10,
			Finished:   true,
			Categories: []string{"a", "b"},
			Thumb: source.Image{
				OriginalName: "thumb.png",
				FileServer:   "https://fs.example",
				Path:         "/img/thumb.png",
			},
		},
		Description: "描述",
		ChineseTeam: "汉化组",
		Tags:        []string{"tag1", "tag2"},
	}
	dl := comicInfoToDownload(comic)
	if dl.ID != "comic-id-1" {
		t.Errorf("ID = %q", dl.ID)
	}
	if dl.Title != "测试漫画" || dl.Author != "作者" {
		t.Errorf("title/author mismatch")
	}
	if dl.PagesCount != 100 || dl.EpsCount != 10 || !dl.Finished {
		t.Errorf("counts/finished mismatch")
	}
	if dl.Description != "描述" || dl.ChineseTeam != "汉化组" {
		t.Errorf("desc/team mismatch")
	}
	if dl.ThumbOriginalName != "thumb.png" ||
		dl.ThumbFileServer != "https://fs.example" ||
		dl.ThumbPath != "/img/thumb.png" {
		t.Errorf("thumb mismatch")
	}
	// categories/tags 是 json 序列化字符串
	var cats []string
	if err := json.Unmarshal([]byte(dl.Categories), &cats); err != nil {
		t.Fatal(err)
	}
	if len(cats) != 2 || cats[0] != "a" || cats[1] != "b" {
		t.Errorf("categories = %v", cats)
	}
	var tags []string
	if err := json.Unmarshal([]byte(dl.Tags), &tags); err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 || tags[0] != "tag1" {
		t.Errorf("tags = %v", tags)
	}
}

func TestSerialize(t *testing.T) {
	// 正常对象
	out, err := serialize(map[string]int{"a": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"a":1}` {
		t.Errorf("serialize = %q", out)
	}
	// err 不为 nil 返回空串 + 透传 err
	_, err = serialize(nil, errors.New("boom"))
	if err == nil {
		t.Fatal("expected error to pass through")
	}
}
