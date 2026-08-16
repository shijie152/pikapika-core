package network_cache

import (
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
	if v := LoadCache("k2", time.Minute); v != "" {
		t.Fatalf("expired cache = %q", v)
	}
	// 长过期时间仍命中 (2h 旧 < 24h 窗口)
	if v := LoadCache("k2", 24*time.Hour); v != "v" {
		t.Fatalf("24h window should hit for 2h-old, got %q", v)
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
