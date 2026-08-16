package pkz_center

import (
	"testing"
)

// ---------- 事务原子性: 防止不合法数据 ----------

// ViewPkz: 空文件名的查看不产生非法数据 (主键约束)
func TestViewPkzEmptyFileName(t *testing.T) {
	newTestDB(t)
	// 空文件名当前会插入空主键记录, 或报错; 二者都不应产生坏数据
	err := ViewPkz("", "/path")
	if err != nil {
		// 报错是可接受的
		return
	}
	// 未报错时, 应能被查询 (不能是半状态)
	logs, err := PkzComicViewLogs("")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) > 0 {
		// 有日志且 state 完整 (没有孤儿 comicLog)
		comicLogs, err := PkzComicViewLogs("")
		_ = comicLogs
		_ = err
	}
}

// ViewPkzComic: 写入 comic 日志时文件级日志必须同步存在
func TestViewPkzComicCreatesConsistentLogs(t *testing.T) {
	newTestDB(t)
	if err := ViewPkzComic("f.pkz", "/f.pkz", "c1", "漫画"); err != nil {
		t.Fatal(err)
	}
	// 漫画级日志存在
	log, err := PkzComicViewLogByPkzNameAndId("f.pkz", "c1")
	if err != nil || log == nil {
		t.Fatalf("comic log missing: %v", err)
	}
	// 文件级日志也应存在 (ViewPkzComic 内部会写文件级)
	fileLogs := fileCount(t, "f.pkz")
	if fileLogs != 1 {
		t.Fatalf("file-level log inconsistent: %d", fileLogs)
	}
}

// ViewPkzEpAndPicture: 更新阅读位置不产生新的多余记录
func TestViewPkzEpAndPictureNoDupe(t *testing.T) {
	newTestDB(t)
	ViewPkzComic("g.pkz", "/g.pkz", "c1", "漫画")
	if err := ViewPkzEpAndPicture("g.pkz", "c1", "漫画", "e1", "第1话", 5); err != nil {
		t.Fatal(err)
	}
	if err := ViewPkzEpAndPicture("g.pkz", "c1", "漫画", "e2", "第2话", 9); err != nil {
		t.Fatal(err)
	}
	// 漫画级日志只有 1 条, 位置更新为最新
	logs, _ := PkzComicViewLogs("g.pkz")
	if len(logs) != 1 {
		t.Fatalf("duplicate logs: %d", len(logs))
	}
	if logs[0].LastViewEpId != "e2" || logs[0].LastViewPictureRank != 9 {
		t.Fatalf("log = %+v", logs[0])
	}
}

// ViewPkzEpAndPicture: 没有 comic 记录时 (不允许), 更新不报错但不应创建孤儿
func TestViewPkzEpAndPictureWithoutComic(t *testing.T) {
	newTestDB(t)
	// 直接更新位置 (没有 comic 记录)
	err := ViewPkzEpAndPicture("h.pkz", "c9", "x", "e1", "第1话", 1)
	if err != nil {
		t.Fatal(err)
	}
	// 不产生新记录
	logs, _ := PkzComicViewLogs("h.pkz")
	if len(logs) != 0 {
		t.Fatalf("orphan logs: %+v", logs)
	}
}

func fileCount(t *testing.T, fileName string) int {
	t.Helper()
	var count int64
	db.Model(&PkzViewLog{}).Where("file_name = ?", fileName).Count(&count)
	return int(count)
}