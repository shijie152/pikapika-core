package pkz_center

import (
	"os"
	"testing"
)

func newTestDB(t *testing.T) {
	dir, err := os.MkdirTemp("", "pkz-center-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	InitDBConnect(dir)
}

func TestViewPkzLifecycle(t *testing.T) {
	newTestDB(t)
	// 首次查看 -> 创建
	if err := ViewPkz("a.pkz", "/path/a.pkz"); err != nil {
		t.Fatal(err)
	}
	// 再次查看 -> 更新文件路径
	if err := ViewPkz("a.pkz", "/new/path/a.pkz"); err != nil {
		t.Fatal(err)
	}
	log, err := PkzComicViewLogByPkzNameAndId("a.pkz", "comic-1")
	if err == nil || log != nil {
		t.Fatalf("no comic log yet: %+v, %v", log, err)
	}
	// 查看漫画 -> 生成文件级 + 漫画级日志
	if err := ViewPkzComic("a.pkz", "/path/a.pkz", "comic-1", "漫画1"); err != nil {
		t.Fatal(err)
	}
	comicLog, err := PkzComicViewLogByPkzNameAndId("a.pkz", "comic-1")
	if err != nil || comicLog == nil {
		t.Fatalf("comic log = %+v, %v", comicLog, err)
	}
	if comicLog.LastViewComicTitle != "漫画1" {
		t.Fatalf("title = %q", comicLog.LastViewComicTitle)
	}
	// 再查看同一漫画 -> 更新不报错
	if err := ViewPkzComic("a.pkz", "/path/a.pkz", "comic-1", "漫画1"); err != nil {
		t.Fatal(err)
	}
	// 记录阅读位置
	if err := ViewPkzEpAndPicture("a.pkz", "comic-1", "漫画1", "ep-1", "第1话", 5); err != nil {
		t.Fatal(err)
	}
	comicLog, _ = PkzComicViewLogByPkzNameAndId("a.pkz", "comic-1")
	if comicLog.LastViewEpId != "ep-1" || comicLog.LastViewEpName != "第1话" || comicLog.LastViewPictureRank != 5 {
		t.Fatalf("pos = %+v", comicLog)
	}
	// 多本漫画的日志列表
	if err := ViewPkzComic("a.pkz", "/path/a.pkz", "comic-2", "漫画2"); err != nil {
		t.Fatal(err)
	}
	logs, err := PkzComicViewLogs("a.pkz")
	if err != nil || len(logs) != 2 {
		t.Fatalf("logs = %+v, %v", logs, err)
	}
	// 按文件名隔离
	logsOther, _ := PkzComicViewLogs("b.pkz")
	if len(logsOther) != 0 {
		t.Fatalf("b.pkz logs = %+v", logsOther)
	}
}
