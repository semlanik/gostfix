package web

import (
	"testing"
	"time"
)

const alice = "alice@example.com"

// openPages counts the open pages of an address.
func openPages(srv *Server, email string) int {
	srv.notifier.mu.Lock()
	defer srv.notifier.mu.Unlock()
	return len(srv.notifier.notifiers[email])
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not in time: %s", what)
		}
	}
}
