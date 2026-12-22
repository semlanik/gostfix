package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gostfix/internal/locktest"
)

func TestLockHelper(t *testing.T) { locktest.Helper(t) }

func TestDeliverWaitsForLock(t *testing.T) {
	dir := t.TempDir()
	mailbox := filepath.Join(dir, "bob@example.com")
	if err := os.WriteFile(mailbox, nil, 0644); err != nil {
		t.Fatal(err)
	}
	locktest.AssertWaits(t, mailbox, func() error {
		return deliver(dir, "bob@example.com", strings.NewReader("From a\n"))
	})
}
