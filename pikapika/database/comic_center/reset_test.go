package comic_center

import (
	"strings"
	"testing"
)

func TestResetAllOnlyWritesFailures(t *testing.T) {
	newTestDB(t)
	for _, table := range []string{"comic_downloads", "comic_download_eps", "comic_download_pictures"} {
		// Older databases can contain NULL. The queue only accepts zero.
		if err := db.Exec("INSERT INTO " + table + " (id, download_failed) VALUES ('ok', 0), ('failed', 1), ('legacy', NULL)").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("CREATE TRIGGER guard_" + table + " BEFORE UPDATE ON " + table + `
			WHEN OLD.download_failed = 0 BEGIN SELECT RAISE(ABORT, 'unnecessary update'); END`).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := ResetAll(); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"comic_downloads", "comic_download_eps", "comic_download_pictures"} {
		var ready int64
		if err := db.Table(table).Where("download_failed = 0").Count(&ready).Error; err != nil || ready != 3 {
			t.Errorf("%s: %d ready rows, err=%v", table, ready, err)
		}
	}
}

func BenchmarkResetAll(b *testing.B) {
	InitDBConnect(b.TempDir())
	sqlDB, err := db.DB()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { sqlDB.Close() })
	for _, data := range []struct {
		table string
		rows  int
	}{
		{"comic_downloads", 1000},
		{"comic_download_eps", 4000},
		{"comic_download_pictures", 120000},
	} {
		err := db.Exec(`WITH RECURSIVE series(n) AS (
			VALUES(1) UNION ALL SELECT n+1 FROM series WHERE n < ?
		) INSERT INTO `+data.table+` (id, download_failed, download_finished) SELECT n, 0, 1 FROM series`, data.rows).Error
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ResetAll(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestResetUsesPartialIndexesOnExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	InitDBConnect(dir)
	tables := []string{"comic_downloads", "comic_download_eps", "comic_download_pictures"}
	for _, table := range tables {
		if err := db.Exec("DROP INDEX IF EXISTS idx_" + table + "_download_failed").Error; err != nil {
			t.Fatal(err)
		}
	}
	InitDBConnect(dir)
	for _, table := range tables {
		var plan struct{ Detail string }
		err := db.Raw("EXPLAIN QUERY PLAN UPDATE " + table + " SET download_failed = 0 WHERE download_failed IS NOT 0").Scan(&plan).Error
		if err != nil || !strings.Contains(plan.Detail, "idx_"+table+"_download_failed") {
			t.Errorf("reset would scan the whole table %s: %q, err=%v", table, plan.Detail, err)
		}
	}
}
