package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteDurable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	for _, content := range []string{"first content", "second"} { // replaces the first one completely
		if err := WriteDurable(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("content %q, %v, want %q", got, err, content)
		}
	}
	// The directory can't be replaced: nothing may stay behind.
	target := filepath.Join(dir, "directory")
	if err := os.MkdirAll(filepath.Join(target, "x"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteDurable(target, nil); err == nil {
		t.Error("a directory was replaced")
	}
	if err := WriteDurable(filepath.Join(dir, "missing", "file"), nil); err == nil {
		t.Error("a missing directory is no error")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*"+TemporarySuffix)); len(left) != 0 {
		t.Errorf("temporary files are left: %q", left)
	}
}

func TestSyncDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := SyncDirectory(dir); err != nil {
		t.Error(err)
	}
	if err := SyncDirectory(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing directory is no error")
	}
}
