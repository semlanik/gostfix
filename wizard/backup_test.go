package wizard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type copyCall struct {
	name    string
	args    []string
	err     error // of the context during the command
	limited bool  // the context ends within 2 minutes
}

type copyRunner struct {
	t        *testing.T
	backup   string
	fail     string
	leftover bool
	calls    []copyCall
	cancel   context.CancelFunc // called during the copy
}

func (r *copyRunner) Run(ctx context.Context, _ io.Reader, _ io.Writer, name string, args ...string) error {
	deadline, ok := ctx.Deadline()
	r.calls = append(r.calls, copyCall{
		name: name, args: slices.Clone(args), err: ctx.Err(), limited: ok && time.Until(deadline) <= 2*time.Minute,
	})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "cp -a /source/. /backup/") {
		r.checkCopy()
		if r.cancel != nil {
			r.cancel()
		}
	}
	if r.fail != "" && strings.Contains(joined, r.fail) {
		return errors.New("injected copy failure")
	}
	if strings.Contains(joined, " -mindepth 1 -delete") {
		if r.leftover {
			return nil
		}
		return os.Remove(filepath.Join(r.backup+"-incomplete", "data", "data"))
	}
	return nil
}

func (r *copyRunner) checkCopy() {
	incomplete := r.backup + "-incomplete"
	staging := filepath.Join(incomplete, "data")
	info, err := os.Stat(incomplete)
	if err != nil || info.Mode().Perm() != 0700 {
		r.t.Errorf("incomplete directory = %v, err = %v", info, err)
	}
	info, err = os.Stat(staging)
	if err != nil || info.Mode().Perm() != 0700 {
		r.t.Errorf("staging = %v, err = %v", info, err)
	}
	if _, err := os.Stat(r.backup); !os.IsNotExist(err) {
		r.t.Errorf("backup exists during copy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staging, "data"), []byte("data"), 0600); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Chmod(staging, 0755); err != nil {
		r.t.Fatal(err)
	}
}

func TestBackupDir(t *testing.T) {
	now := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)
	if got, want := BackupDir("/srv/mail/", now), "/srv/mail-2026-03-04-050607-backup"; got != want {
		t.Fatalf("BackupDir() = %q, want %q", got, want)
	}
}

func TestMountArg(t *testing.T) {
	for _, tt := range []struct {
		source   string
		readOnly bool
		want     string
	}{
		{"/srv/data", false, "type=bind,source=/srv/data,target=/x"},
		{"/srv/data", true, "type=bind,source=/srv/data,target=/x,readonly"},
		{"/srv/a, b", false, `type=bind,"source=/srv/a, b",target=/x`},
		{`/srv/a"b`, false, `type=bind,"source=/srv/a""b",target=/x`},
	} {
		if got := mountArg(tt.source, "/x", tt.readOnly); got != tt.want {
			t.Errorf("mountArg(%q) = %q, want %q", tt.source, got, tt.want)
		}
	}
}

func TestMoveData(t *testing.T) {
	dir := t.TempDir() + "/mail"
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	backup := dir + "-backup"
	if err := MoveData(dir, backup); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("source still exists: %v", err)
	}
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0700 {
		t.Fatalf("backup mode = %o, want 700", info.Mode().Perm())
	}

	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := MoveData(dir, backup); err == nil {
		t.Fatal("MoveData accepted an existing backup")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the source is gone: %v", err)
	}
}

func TestCopyDataFailureAndCleanup(t *testing.T) {
	for _, leftover := range []bool{false, true} {
		t.Run(fmt.Sprintf("leftover=%v", leftover), func(t *testing.T) {
			root := t.TempDir()
			dir, backup := filepath.Join(root, "mail"), filepath.Join(root, "backup")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			r := &copyRunner{t: t, backup: backup, fail: "cp -a", leftover: leftover}
			err := CopyData(context.Background(), r, io.Discard, "image", dir, backup)
			if err == nil || !strings.Contains(err.Error(), "injected copy failure") {
				t.Fatalf("CopyData error = %v", err)
			}
			incomplete := backup + "-incomplete"
			info, statErr := os.Stat(incomplete)
			if leftover {
				if statErr != nil || info.Mode().Perm() != 0700 {
					t.Fatalf("incomplete = %v, err = %v", info, statErr)
				}
				if !strings.Contains(err.Error(), incomplete) {
					t.Fatalf("error %q does not name %q", err, incomplete)
				}
			} else if !os.IsNotExist(statErr) {
				t.Fatalf("incomplete remains: %v", statErr)
			}
			if len(r.calls) != 2 || !strings.Contains(strings.Join(r.calls[1].args, " "), "-mindepth 1 -delete") {
				t.Fatalf("calls = %#v", r.calls)
			}
		})
	}
}

func TestCopyDataCancelledContext(t *testing.T) {
	root := t.TempDir()
	dir, backup := filepath.Join(root, "mail"), filepath.Join(root, "backup")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &copyRunner{t: t, backup: backup, fail: "cp -a", cancel: cancel}
	if err := CopyData(ctx, r, io.Discard, "image", dir, backup); err == nil {
		t.Error("a cancelled copy is no backup")
	}
	if len(r.calls) != 2 || r.calls[1].err != nil || !r.calls[1].limited {
		t.Errorf("the cleanup needs its own context with a limit: %+v", r.calls)
	}
	if exists(backup) || exists(backup+"-incomplete") {
		t.Error("the incomplete copy is left behind")
	}
}

func TestCopyDataExistingBackup(t *testing.T) {
	root := t.TempDir()
	dir, backup := filepath.Join(root, "mail"), filepath.Join(root, "backup")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	r := &copyRunner{t: t, backup: backup}
	if err := CopyData(context.Background(), r, io.Discard, "image", dir, backup); err == nil {
		t.Fatal("CopyData accepted an existing backup")
	}
	if len(r.calls) != 0 {
		t.Fatalf("unexpected commands: %#v", r.calls)
	}
}

func TestCopyDataArguments(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "mail, archive")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil { // whatever the umask is
		t.Fatal(err)
	}
	if err := os.Symlink("../real-mail", filepath.Join(dir, "mail")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "real-mail"), 0755); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(root, "backup")
	r := &copyRunner{t: t, backup: backup}
	if err := CopyData(context.Background(), r, io.Discard, "image", dir, backup); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(backup+"-incomplete", "data")
	script := `cp -a /source/. /backup/ || exit 1; for name; do rm "/backup/$name" && cp -a "/linked/$name" "/backup/$name" || exit 1; done; sync`
	want := []string{"run", "--rm", "--init", "--network", "none", "--entrypoint", "sh",
		"--mount", mountArg(dir, "/source", true), "--mount", mountArg(staging, "/backup", false),
		"--mount", mountArg(filepath.Join(root, "real-mail"), "/linked/mail", true),
		"image", "-c", script, "sh", "mail"}
	if len(r.calls) != 1 || r.calls[0].name != "docker" || !reflect.DeepEqual(r.calls[0].args, want) {
		t.Fatalf("copy call = %#v, want docker %q", r.calls, want)
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("backup = %v, err = %v", info, err)
	}
	if data, _ := os.ReadFile(filepath.Join(backup, "data")); string(data) != "data" {
		t.Errorf("the copied file isn't directly in the backup: %q", data)
	}
	assertMode(t, dir, 0755)
	if exists(backup + "-incomplete") {
		t.Error("the enclosing directory is left behind")
	}
}

func TestCopyDataKeepsInterruptedBackup(t *testing.T) {
	root := t.TempDir()
	dir, backup := filepath.Join(root, "mail"), filepath.Join(root, "backup")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(backup+"-incomplete", "data", "mail")
	writeTestFile(t, left, "old")
	r := &copyRunner{t: t, backup: backup}
	if err := CopyData(context.Background(), r, io.Discard, "image", dir, backup); err == nil {
		t.Error("CopyData reused the directory of an interrupted backup")
	}
	if data, _ := os.ReadFile(left); string(data) != "old" || len(r.calls) != 0 {
		t.Errorf("content = %q, calls = %+v", data, r.calls)
	}
}

func TestSwapData(t *testing.T) {
	parent := t.TempDir()
	dir, restored := filepath.Join(parent, "data"), filepath.Join(parent, "restored")
	writeTestFile(t, filepath.Join(dir, "a"), "present")
	writeTestFile(t, filepath.Join(restored, "a"), "old")
	content := func(dir string) string {
		data, _ := os.ReadFile(filepath.Join(dir, "a"))
		return string(data)
	}
	if err := SwapData(dir, restored); err != nil || content(dir) != "old" || content(restored) != "present" {
		t.Fatalf("%v, %q, %q", err, content(dir), content(restored))
	}
	if err := SwapData(dir, filepath.Join(parent, "missing")); err == nil || content(dir) != "old" {
		t.Errorf("%v, %q", err, content(dir))
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 2 {
		t.Errorf("left behind: %v", entries)
	}
}

// Without an exchange in one step SwapData renames three times. After each of
// them the data has to be found.
func TestSwapDataWithoutExchange(t *testing.T) {
	exchangeDirs = func(a, b string) error { return errors.ErrUnsupported }
	t.Cleanup(func() { exchangeDirs = exchange })
	content := func(dir string) string {
		data, _ := os.ReadFile(filepath.Join(dir, "a"))
		return string(data)
	}
	prepare := func(t *testing.T) (dir, restored string) {
		dir = filepath.Join(t.TempDir(), "data")
		restored = BackupDir(dir, time.Now())
		writeTestFile(t, filepath.Join(dir, "a"), "present")
		writeTestFile(t, filepath.Join(restored, "a"), "old")
		return dir, restored
	}

	dir, restored := prepare(t)
	if err := SwapData(dir, restored); err != nil || content(dir) != "old" || content(restored) != "present" || exists(restored+swapSuffix) {
		t.Fatalf("%v, %q, %q", err, content(dir), content(restored))
	}
	if left, err := UndoSwap(dir); left != "" || err != nil || content(dir) != "old" {
		t.Errorf("a complete swap was undone: %q, %v", left, err)
	}

	for renames, wantLeft := range []bool{false, false, true} {
		dir, restored := prepare(t)
		steps := [][2]string{{restored, restored + swapSuffix}, {dir, restored}}
		for _, step := range steps[:renames] {
			if err := os.Rename(step[0], step[1]); err != nil {
				t.Fatal(err)
			}
		}
		left, err := UndoSwap(dir + "/")
		if err != nil || (left != "") != wantLeft || content(dir) != "present" {
			t.Errorf("interrupted after %d renames: %q, %v, data = %q", renames, left, err, content(dir))
		}
		if wantLeft && content(left) != "old" {
			t.Errorf("%s = %q", left, content(left))
		}
	}

	// Directories of others, and a new installation.
	parent := t.TempDir()
	dir = filepath.Join(parent, "data")
	other := BackupDir(filepath.Join(parent, "data-2"), time.Now())
	writeTestFile(t, filepath.Join(other, "a"), "x")
	writeTestFile(t, filepath.Join(other+swapSuffix, "a"), "x")
	if left, err := UndoSwap(dir); left != "" || err != nil || exists(dir) {
		t.Errorf("%q, %v", left, err)
	}
	if left, err := UndoSwap(filepath.Join(parent, "missing", "data")); left != "" || err != nil {
		t.Errorf("%q, %v", left, err)
	}
}

// secrets/ may be a link: the copy must not be readable for others.
func TestCopyScriptKeepsModeOfLinkedDirectory(t *testing.T) {
	root := t.TempDir()
	source, linked, backup := filepath.Join(root, "source"), filepath.Join(root, "linked"), filepath.Join(root, "backup")
	writeTestFile(t, filepath.Join(linked, "secrets", "key"), "secret")
	if err := errors.Join(os.Mkdir(source, 0755), os.Mkdir(backup, 0755), os.Chmod(filepath.Join(linked, "secrets"), 0700),
		os.Symlink("../linked/secrets", filepath.Join(source, "secrets"))); err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer("/source/", source+"/", "/linked/", linked+"/", "/backup/", backup+"/").Replace(copyScript)
	script = strings.Replace(script, "; sync", "", 1)
	if out, err := exec.Command("sh", "-c", script, "sh", "secrets").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	info, err := os.Lstat(filepath.Join(backup, "secrets"))
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Errorf("%v, %v", info, err)
	}
	if data, _ := os.ReadFile(filepath.Join(backup, "secrets", "key")); string(data) != "secret" {
		t.Errorf("key = %q", data)
	}
}

// One version of Alpine for everything: an update of the Dockerfile must not leave the other one behind.
func TestCopyImageIsThatOfTheDockerfile(t *testing.T) {
	data, err := os.ReadFile("../docker/gostfix.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\nFROM "+copyImage+"\n") {
		t.Errorf("the Dockerfile doesn't use %s", copyImage)
	}
}
