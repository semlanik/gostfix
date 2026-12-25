package main

import (
	"errors"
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

// The scanner removes the file of a mailbox, or somebody replaces it.
func TestDeliverToReplacedFile(t *testing.T) {
	for name, change := range map[string]func(path string) error{
		"removed": os.Remove,
		"replaced": func(path string) error {
			return errors.Join(os.WriteFile(path+".new", []byte("From x\n"), 0644), os.Rename(path+".new", path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mailbox := filepath.Join(dir, "bob@example.com")
			if err := os.WriteFile(mailbox, nil, 0644); err != nil {
				t.Fatal(err)
			}
			locktest.AssertWaits(t, mailbox, func() error {
				return deliver(dir, "bob@example.com", strings.NewReader("From a\n"))
			}, func() error { return change(mailbox) })
			if got, err := os.ReadFile(mailbox); err != nil || !strings.HasSuffix(string(got), "From a\n") {
				t.Errorf("the mail is lost: %q, %v", got, err)
			}
		})
	}
}
