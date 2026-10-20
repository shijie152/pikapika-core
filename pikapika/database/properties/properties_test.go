package properties

import (
	"os"
	"testing"
)

func newTestDB(t *testing.T) {
	dir, err := os.MkdirTemp("", "properties-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	InitDBConnect(dir)
}

func TestLoadDefault(t *testing.T) {
	newTestDB(t)
	v, err := LoadProperty("missing-key", "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if v != "fallback" {
		t.Fatalf("default = %q", v)
	}
}

func TestSaveAndLoad(t *testing.T) {
	newTestDB(t)
	if err := SaveProperty("k1", "v1"); err != nil {
		t.Fatal(err)
	}
	v, _ := LoadProperty("k1", "")
	if v != "v1" {
		t.Fatalf("load = %q", v)
	}
	// 覆盖写
	if err := SaveProperty("k1", "v2"); err != nil {
		t.Fatal(err)
	}
	v, _ = LoadProperty("k1", "")
	if v != "v2" {
		t.Fatalf("after overwrite = %q", v)
	}
	// 无重复行
	var count int64
	db.Model(&Property{}).Where("k = ?", "k1").Count(&count)
	if count != 1 {
		t.Fatalf("rows for k1 = %d, want 1", count)
	}
}

func TestTypedProperties(t *testing.T) {
	newTestDB(t)

	// bool
	if err := SaveBoolProperty("flag", true); err != nil {
		t.Fatal(err)
	}
	if v, _ := LoadBoolProperty("flag", false); !v {
		t.Fatal("bool should be true")
	}
	if err := SaveBoolProperty("flag", false); err != nil {
		t.Fatal(err)
	}
	if v, _ := LoadBoolProperty("flag", true); v {
		t.Fatal("bool should be false")
	}
	// 缺失返回默认
	if v, _ := LoadBoolProperty("nope", true); !v {
		t.Fatal("missing bool should return default")
	}

	// int
	if err := SaveIntProperty("n", 42); err != nil {
		t.Fatal(err)
	}
	if v, _ := LoadIntProperty("n", 0); v != 42 {
		t.Fatalf("int = %d", v)
	}
	// 非法值
	if err := SaveProperty("bad", "not-a-number"); err != nil {
		t.Fatal(err)
	}
	if v, _ := LoadIntProperty("bad", 0); v != 0 {
		t.Fatalf("bad int = %d", v)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	newTestDB(t)
	SaveToken("tok-123")
	if v, _ := LoadToken(); v != "tok-123" {
		t.Fatalf("token = %q", v)
	}
	SaveTokenTime(123456)
	if v, _ := LoadTokenTime(); v != 123456 {
		t.Fatalf("token time = %d", v)
	}
}

func TestAccountAndProxyProperties(t *testing.T) {
	newTestDB(t)
	if err := SaveProxy("http://127.0.0.1:8888"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadProxy(); got != "http://127.0.0.1:8888" {
		t.Fatalf("proxy = %q", got)
	}
	if err := SaveUsername("user@example.com"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadUsername(); got != "user@example.com" {
		t.Fatalf("username = %q", got)
	}
	if err := SavePassword("secret"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadPassword(); got != "secret" {
		t.Fatalf("password = %q", got)
	}
	if _, err := LoadBoolProperty("bad-bool", false); err != nil {
		// 缺失属性会返回默认值，不应报错。
		t.Fatal(err)
	}
	if err := SaveProperty("bad-bool", "maybe"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBoolProperty("bad-bool", false); err == nil {
		t.Fatal("invalid bool should return an error")
	}
}

func TestLoadPropertiesMergesDefaults(t *testing.T) {
	newTestDB(t)
	if err := SaveProperty("present", "value"); err != nil {
		t.Fatal(err)
	}
	values, err := LoadProperties(map[string]string{
		"present": "default",
		"missing": "fallback",
	})
	if err != nil {
		t.Fatal(err)
	}
	if values["present"] != "value" {
		t.Fatalf("present = %q", values["present"])
	}
	if values["missing"] != "fallback" {
		t.Fatalf("missing = %q", values["missing"])
	}
}
