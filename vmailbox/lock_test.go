package vmailbox

import (
	"os"
	"path/filepath"
	"testing"

	"gostfix/internal/locktest"
)

func TestLockHelper(t *testing.T) { locktest.Helper(t) }

func TestTransactionsWaitForPostfixLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmailbox.lmdb")
	v := NewVMailboxLMDB()
	if err := v.Open(path); err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	locktest.AssertWaits(t, path, func() error { return v.Add("a@example.com", "owner") })
	locktest.AssertWaits(t, path, func() error { _, err := v.ReadAll(); return err })
	locktest.AssertWaits(t, path, func() error { return v.Remove("a@example.com") })
	if _, err := os.Stat(path + "-lock"); err == nil {
		t.Error("LMDB lock file exists, built-in locking must be disabled")
	}
}
