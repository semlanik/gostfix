// Package locktest checks that code waits for fcntl locks of other processes.
package locktest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	helperFile = "LOCK_HELPER_FILE"
	// timeout only ends tests that hang, no result depends on it.
	timeout = 30 * time.Second
)

// Helper is the process that holds the lock. A package that uses AssertWaits
// has to call it from a test named TestLockHelper.
func Helper(t *testing.T) {
	path := os.Getenv(helperFile)
	if path == "" {
		t.Skip("helper process of the locking tests")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLKW, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// AssertWaits runs action while another process (fcntl locks don't exclude the
// same one) has locked path. The action must block and succeed afterwards. The
// functions meanwhile run while it is blocked.
func AssertWaits(t *testing.T, path string, action func() error, meanwhile ...func() error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(), helperFile+"="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	unlock := func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	defer unlock()
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "locked\n" {
		t.Fatalf("lock helper said %q", line)
	}

	done := make(chan error, 1)
	go func() { done <- action() }()
	for !hasWaiter(t, path) {
		select {
		case err := <-done:
			t.Fatalf("finished while another process held the lock (err = %v)", err)
		case <-ctx.Done():
			t.Fatal("neither finished nor waits for the lock")
		case <-time.After(5 * time.Millisecond):
		}
	}

	for _, f := range meanwhile {
		if err := f(); err != nil {
			t.Fatal(err)
		}
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(timeout):
		t.Fatal("still blocked after the lock was released")
	}
}

// hasWaiter looks for a blocked request in the lock table of the kernel:
// "1: -> POSIX  ADVISORY  WRITE PID MAJOR:MINOR:INODE START END".
func hasWaiter(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	locks, err := os.ReadFile("/proc/locks")
	if err != nil {
		t.Fatal(err)
	}
	inode := fmt.Sprintf(":%d ", info.Sys().(*syscall.Stat_t).Ino)
	for line := range strings.Lines(string(locks)) {
		if strings.Contains(line, "-> POSIX") && strings.Contains(line, inode) {
			return true
		}
	}
	return false
}
