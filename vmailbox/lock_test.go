package vmailbox

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"syscall"
	"testing"
	"time"
)

func TestTransactionsWaitForPostfixLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmailbox.lmdb")
	v := NewVMailboxLMDB()
	if err := v.Open(path); err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	assertWaitsForLock(t, path, func() error { return v.Add("a@example.com") })
	assertWaitsForLock(t, path, func() error { _, err := v.ReadAll(); return err })
	assertWaitsForLock(t, path, func() error { return v.Remove("a@example.com") })
	if _, err := os.Stat(path + "-lock"); err == nil {
		t.Error("LMDB lock file exists, built-in locking must be disabled")
	}
}

// lockInChild locks path with fcntl in another process (fcntl locks do not
// exclude the same process) and returns a function releasing the lock.
func lockInChild(t *testing.T, path string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(), "LOCK_HELPER_FILE="+path)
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
	if line, _ := bufio.NewReader(stdout).ReadString(0x0a); line != "locked\n" {
		t.Fatalf("lock helper said %q", line)
	}
	return func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}
}

func TestLockHelper(t *testing.T) {
	path := os.Getenv("LOCK_HELPER_FILE")
	if path == "" {
		t.Skip("helper process of the locking tests")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLKW, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = f.Close()
}

func assertWaitsForLock(t *testing.T, path string, action func() error) {
	t.Helper()
	unlock := lockInChild(t, path)
	done := make(chan error, 1)
	go func() { done <- action() }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("finished while another process held the lock (err = %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still blocked after the lock was released")
	}
}
