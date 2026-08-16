package utils

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReasonableFileName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"hello world", "hello world"},
		{"a\\b/c*d?e<f>g|h", "a_b_c_d_e_f_g_h"},
		{"", ""},
		{"中文标题 正常", "中文标题 正常"},
		{"all:bad_chars\\/", "all:bad_chars__"},
	}
	for _, c := range cases {
		if got := ReasonableFileName(c.in); got != c.want {
			t.Errorf("ReasonableFileName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMkdirAndExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b", "c")
	Mkdir(dir)
	ok, err := Exists(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected dir to exist after Mkdir")
	}
	// 重复创建不报错
	Mkdir(dir)

	notExist, err := Exists(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if notExist {
		t.Fatal("expected false for missing path")
	}

	// 文件存在
	f := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(f, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	ok, err = Exists(f)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected file to exist")
	}
}

func TestHashLockDeterministic(t *testing.T) {
	a := HashLock("key-a")
	b := HashLock("key-a")
	if a != b {
		t.Fatal("same key must map to same mutex")
	}
	c := HashLock("key-b")
	if a == c {
		t.Fatal("expected different lock for different key (32 slots, high chance)")
	}
}

func TestHashLockConcurrent(t *testing.T) {
	lock := HashLock("shared")
	var wg sync.WaitGroup
	counter := 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lock.Lock()
			counter++
			lock.Unlock()
		}()
	}
	wg.Wait()
	if counter != 100 {
		t.Fatalf("counter = %d, want 100", counter)
	}
}

func TestTimestamp(t *testing.T) {
	before := time.Now().UnixMilli()
	ts := Timestamp()
	after := time.Now().UnixMilli()
	if ts < before || ts > after {
		t.Fatalf("Timestamp() = %d, want between %d and %d", ts, before, after)
	}
}

func TestUUIDFormat(t *testing.T) {
	u := UUID()
	parts := strings.Split(u, "-")
	if len(parts) != 5 {
		t.Fatalf("UUID %q does not have 5 segments", u)
	}
	if len(u) != 36 {
		t.Fatalf("UUID %q length %d, want 36", u, len(u))
	}
	if UUID() == UUID() {
		t.Fatal("two UUIDs should differ")
	}
}
