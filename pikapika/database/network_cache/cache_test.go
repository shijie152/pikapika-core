package network_cache

import (
	"context"
	"os"
	"testing"
	"time"
)

func newTestDB(t *testing.T) {
	dir, err := os.MkdirTemp("", "network-cache-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	InitDBConnect(dir)
}

func TestSQLitePragmasApplyToEveryConnection(t *testing.T) {
	newTestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	first, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var firstTimeout, secondTimeout int
	if err := first.QueryRowContext(context.Background(), "PRAGMA busy_timeout").
		Scan(&firstTimeout); err != nil {
		t.Fatal(err)
	}
	if err := second.QueryRowContext(context.Background(), "PRAGMA busy_timeout").
		Scan(&secondTimeout); err != nil {
		t.Fatal(err)
	}
	if firstTimeout != 5000 || secondTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, %d", firstTimeout, secondTimeout)
	}
}

func TestSaveAndLoadCache(t *testing.T) {
	newTestDB(t)
	// 未命中返回空
	if v := LoadCache("k1", time.Hour); v != "" {
		t.Fatalf("missing cache = %q", v)
	}
	// 保存后命中
	SaveCache("k1", "v1")
	if v := LoadCache("k1", time.Hour); v != "v1" {
		t.Fatalf("cache = %q", v)
	}
	// 覆盖写
	SaveCache("k1", "v2")
	if v := LoadCache("k1", time.Hour); v != "v2" {
		t.Fatalf("after overwrite = %q", v)
	}
}

func TestCacheExpiry(t *testing.T) {
	newTestDB(t)
	SaveCache("k2", "v")
	// 过期时间以内命中
	if v := LoadCache("k2", time.Minute); v != "v" {
		t.Fatalf("fresh cache = %q", v)
	}
	// 把 updated_at 改旧, 模拟过期
	past := time.Now().Add(-2 * time.Hour)
	if err := db.Model(&NetworkCache{}).Where("k = ?", "k2").
		Update("updated_at", past).Error; err != nil {
		t.Fatal(err)
	}
	memorySet("k2", "v", past)
	if v := LoadCache("k2", time.Minute); v != "" {
		t.Fatalf("expired cache = %q", v)
	}
	// 长过期时间仍命中 (2h 旧 < 24h 窗口)
	if v := LoadCache("k2", 24*time.Hour); v != "v" {
		t.Fatalf("24h window should hit for 2h-old, got %q", v)
	}
}

func TestMemoryCacheHitAndInvalidation(t *testing.T) {
	newTestDB(t)
	SaveCache("hot", "value")
	if err := db.Unscoped().Delete(&NetworkCache{}, "k = ?", "hot").Error; err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("hot", time.Hour); v != "value" {
		t.Fatalf("memory cache = %q", v)
	}
	if err := RemoveCache("hot"); err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("hot", time.Hour); v != "" {
		t.Fatalf("memory cache was not invalidated: %q", v)
	}

	SaveCache("stale", "old")
	if err := db.Model(&NetworkCache{}).Where("k = ?", "stale").
		Update("updated_at", time.Now().Add(-2*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	memorySet("stale", "old", time.Now().Add(-2*time.Hour))
	if v := LoadCache("stale", time.Minute); v != "" {
		t.Fatalf("stale memory cache = %q", v)
	}
	if v, ok := LoadAnyCache("stale"); !ok || v != "old" {
		t.Fatalf("stale fallback = %q, %v", v, ok)
	}
}

func TestRemoveCache(t *testing.T) {
	newTestDB(t)
	SaveCache("k3", "v")
	if err := RemoveCache("k3"); err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("k3", time.Hour); v != "" {
		t.Fatalf("after remove = %q", v)
	}
	// 删除不存在的 key 不报错
	if err := RemoveCache("nope"); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveCachesLike(t *testing.T) {
	newTestDB(t)
	SaveCache("COMICS$a$1", "1")
	SaveCache("COMICS$b$1", "2")
	SaveCache("OTHER", "3")
	if err := RemoveCaches("COMICS%"); err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("COMICS$a$1", time.Hour); v != "" {
		t.Fatalf("a not removed: %q", v)
	}
	if v := LoadCache("COMICS$b$1", time.Hour); v != "" {
		t.Fatalf("b not removed: %q", v)
	}
	if v := LoadCache("OTHER", time.Hour); v != "3" {
		t.Fatalf("other should survive: %q", v)
	}
}

func TestRemoveAllAndEarliest(t *testing.T) {
	newTestDB(t)
	SaveCache("x1", "1")
	SaveCache("x2", "2")
	// Earliest: 改旧一条
	past := time.Now().Add(-2 * time.Hour)
	if err := db.Model(&NetworkCache{}).Where("k = ?", "x1").
		Update("updated_at", past).Error; err != nil {
		t.Fatal(err)
	}
	memorySet("x1", "1", past)
	if err := RemoveEarliest(time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("x1", time.Hour); v != "" {
		t.Fatalf("x1 should be removed: %q", v)
	}
	if v := LoadCache("x2", time.Hour); v != "2" {
		t.Fatalf("x2 should survive: %q", v)
	}
	// RemoveAll
	if err := RemoveAll(); err != nil {
		t.Fatal(err)
	}
	if v := LoadCache("x2", time.Hour); v != "" {
		t.Fatalf("after RemoveAll: %q", v)
	}
}
