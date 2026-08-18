package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitApplicationCreatesBackendLayout(t *testing.T) {
	root := t.TempDir()
	InitApplication(root)
	for _, name := range []string{"databases", "pictures/remote", "download", "tmp"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil || !info.IsDir() {
			t.Fatalf("application directory %s: %v", name, err)
		}
	}
}
