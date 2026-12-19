package pikapika

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"pikapika/pikapika/database/comic_center"
)

func TestDownloadIndexAndCards(t *testing.T) {
	setupDataTest(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		mustDl(t, id)
	}
	if err := comic_center.MoveDownloadToFolder([]string{"a", "b", "c"}, "书架"); err != nil {
		t.Fatal(err)
	}
	if err := comic_center.ViewComicUpdateInfo(&comic_center.ComicView{
		ComicInfo: comic_center.ComicInfo{ComicSimple: comic_center.ComicSimple{ID: "c"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "d"} {
		if err := comic_center.DownloadSuccess(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := comic_center.Deleting("b"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		params string
		ids    []string
	}{
		{`{"pageSize":1}`, []string{"c", "a", "b", "d"}},
		{`{"pageSize":1,"search":"下载","customFolder":"书架"}`, []string{"c", "a", "b"}},
		{`{"pageSize":1,"search":" 下载B "}`, []string{"b"}},
		{`{"pageSize":1,"exportableOnly":true}`, []string{"a", "d"}},
		{`{"pageSize":1,"search":"%"}`, []string{}},
	} {
		out, err := FlatInvoke("allDownloads", tc.params)
		var got struct {
			IDs   []string
			Items []map[string]any
		}
		if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.IDs == nil || !slices.Equal(got.IDs, tc.ids) {
			t.Fatalf("index %s: ids=%v, want %v, err=%v", tc.params, got.IDs, tc.ids, err)
		}
		if got.Items == nil || len(got.Items) != min(1, len(tc.ids)) {
			t.Fatalf("first page size = %d", len(got.Items))
		}
		if len(tc.ids) > 0 && (got.Items[0]["id"] != tc.ids[0] || got.Items[0]["title"] != "下载"+tc.ids[0]) {
			t.Fatalf("wrong first card: %v", got.Items)
		}
	}
	for _, tc := range []struct {
		params string
		want   int
	}{
		{`{"ids":["d","b","d","missing"]}`, 2},
		{`{"ids":[]}`, 0},
	} {
		out, err := FlatInvoke("allDownloads", tc.params)
		var cards []map[string]any
		if err != nil || json.Unmarshal([]byte(out), &cards) != nil || cards == nil || len(cards) != tc.want {
			t.Fatalf("cards %s: count=%d, err=%v", tc.params, len(cards), err)
		}
		for _, card := range cards {
			if card["id"] != "d" && card["id"] != "b" {
				t.Fatalf("unexpected id: %v", card["id"])
			}
			for _, field := range []string{
				"id", "title", "author", "categories", "finished",
				"thumbFileServer", "thumbPath", "thumbLocalPath",
				"selectedPictureCount", "downloadPictureCount",
				"downloadFinished", "downloadFailed", "deleting",
			} {
				if _, ok := card[field]; !ok {
					t.Errorf("missing %s", field)
				}
			}
			if _, ok := card["description"]; ok {
				t.Error("the list must omit the description")
			}
		}
	}
	for _, bad := range []string{
		`{"pageSize":-1}`, `{"pageSize":5000}`, `{"ids":[],"pageSize":2}`,
		`{"ids":[` + strings.Repeat(`"id",`, 128) + `"id"]}`,
	} {
		if _, err := FlatInvoke("allDownloads", bad); err == nil {
			t.Errorf("invalid request accepted: %s", bad)
		}
	}
}

func BenchmarkDownloadList(b *testing.B) {
	comic_center.InitDBConnect(b.TempDir())
	description := strings.Repeat("示例说明。", 18)
	for i := 0; i < 5000; i++ {
		id := fmt.Sprintf("book%06d", i)
		record := &comic_center.ComicDownload{
			ComicSimple: comic_center.ComicSimple{ID: id, Title: "下载 " + id, Author: "作者"},
			Description: description, DownloadFinished: true,
		}
		if err := comic_center.CreateDownload(record, &[]comic_center.ComicDownloadEp{}); err != nil {
			b.Fatal(err)
		}
		if err := comic_center.ViewComicUpdateInfo(&comic_center.ComicView{
			ComicInfo: comic_center.ComicInfo{ComicSimple: record.ComicSimple},
		}); err != nil {
			b.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, params string }{
		{"full", `{"search":""}`},
		{"index", `{"search":"","pageSize":48}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var result string
			for i := 0; i < b.N; i++ {
				var err error
				result, err = allDownloads(tc.params)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(result)), "bytes/response")
		})
	}
}

func TestDownloadCoversUseTheExistingImagePath(t *testing.T) {
	setupDataTest(t)
	oldDir := downloadDir
	t.Cleanup(func() { downloadDir = oldDir })
	downloadDir = t.TempDir()
	const cover = "a/封面.jpg"
	comic := &comic_center.ComicDownload{
		ComicSimple: comic_center.ComicSimple{ID: "a"}, ThumbLocalPath: cover,
	}
	if err := comic_center.CreateDownload(comic, &[]comic_center.ComicDownloadEp{}); err != nil {
		t.Fatal(err)
	}
	mustDl(t, "b")
	path, err := FlatInvoke("downloadImagePath", cover)
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []string{`{"pageSize":2}`, `{"ids":["b","a"]}`, `{}`} {
		out, err := FlatInvoke("allDownloads", params)
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Items []map[string]any }
		if strings.HasPrefix(out, "[") {
			err = json.Unmarshal([]byte(out), &result.Items)
		} else {
			err = json.Unmarshal([]byte(out), &result)
		}
		if err != nil || len(result.Items) != 2 {
			t.Fatalf("%s: %d cards, err=%v", params, len(result.Items), err)
		}
		for _, card := range result.Items {
			fullPath, hasPath := card["thumbFilePath"]
			if card["id"] == "a" && params != "{}" {
				if fullPath != path || card["thumbLocalPath"] != cover {
					t.Errorf("%s: expected a cover at %s, got %v", params, path, fullPath)
				}
			} else if hasPath {
				t.Errorf("%s: unexpected cover path for %s", params, card["id"])
			}
		}
	}
}
