package wizard

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// copyImage copies the data if the gostfix image doesn't exist.
const copyImage = "alpine:3.23"

const backupTime = "2006-01-02-150405"

// BackupDir returns the name of a backup next to dir.
func BackupDir(dir string, now time.Time) string {
	return filepath.Clean(dir) + "-" + now.Format(backupTime) + "-backup"
}

// FreeBackupDir returns the first name from now on that doesn't exist.
func FreeBackupDir(dir string, now time.Time) string {
	for {
		if backup := BackupDir(dir, now); !exists(backup) && !exists(backup+"-incomplete") {
			return backup
		}
		now = now.Add(time.Second)
	}
}

// MoveData renames dir to backup.
func MoveData(dir, backup string) error {
	if exists(backup) {
		return fmt.Errorf("backup %s already exists", backup)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0700 {
		return fmt.Errorf("directory %s has mode %o, want 700", dir, info.Mode().Perm())
	}
	return os.Rename(dir, backup)
}

// swapSuffix is added to the name of the restored data while SwapData renames it.
const swapSuffix = "-swap"

var exchangeDirs = exchange // tests replace it

// SwapData makes restored the data directory dir, and gives the data of dir the
// name of restored. If it fails both are as before.
func SwapData(dir, restored string) error {
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	if err := exchangeDirs(dir, restored); err == nil {
		return nil
	}
	// Not every system and file system can do it in one step. UndoSwap repairs
	// what an interruption leaves.
	other := restored + swapSuffix
	if exists(other) {
		return fmt.Errorf("%s already exists", other)
	}
	if err := os.Rename(restored, other); err != nil {
		return err
	}
	if err := os.Rename(dir, restored); err != nil {
		return errors.Join(err, os.Rename(other, restored))
	}
	if err := os.Rename(other, dir); err != nil {
		return errors.Join(err, os.Rename(restored, dir), os.Rename(other, restored))
	}
	return nil
}

// followLinks is like filepath.EvalSymlinks, but the target may be missing.
func followLinks(path string) (string, error) {
	path = filepath.Clean(path)
	for range 40 { // like Linux
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return "", err
		}
		path = filepath.Join(parent, filepath.Base(path))
		target, err := os.Readlink(path)
		if err != nil {
			return path, nil // not a link, or missing
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(parent, target)
		}
		path = target
	}
	return "", fmt.Errorf("%s has too many links", path)
}

// UndoSwap puts the data back if SwapData was interrupted while dir didn't exist.
// It returns the restored data, which isn't needed any more, or "" if there was
// nothing to do.
func UndoSwap(dir string) (string, error) {
	dir, err := followLinks(dir)
	if err != nil {
		return "", nil
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", nil // also if it can't be read, that is reported later
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), "-backup"+swapSuffix)
		if !ok {
			continue
		}
		date, ok := strings.CutPrefix(name, filepath.Base(dir)+"-")
		if _, err := time.Parse(backupTime, date); !ok || err != nil {
			continue
		}
		other := filepath.Join(filepath.Dir(dir), entry.Name())
		present := strings.TrimSuffix(other, swapSuffix)
		if !exists(present) {
			continue // interrupted before dir was renamed
		}
		return other, os.Rename(present, dir)
	}
	return "", nil
}

// copyScript puts linked directories themselves in the place of the links, with
// owner and mode: secrets/ is only for root.
const copyScript = `cp -a /source/. /backup/ || exit 1; for name; do rm "/backup/$name" && cp -a "/linked/$name" "/backup/$name" || exit 1; done; sync`

// CopyData copies dir to backup. The files belong to several users, so it's done
// by root in a container of image.
func CopyData(ctx context.Context, r Runner, out io.Writer, image, dir, backup string) error {
	incomplete := backup + "-incomplete"
	if exists(backup) {
		return fmt.Errorf("backup %s already exists", backup)
	}
	if exists(incomplete) {
		return fmt.Errorf("incomplete copy %s already exists", incomplete)
	}
	if err := os.Mkdir(incomplete, 0700); err != nil {
		return err
	}

	staging := filepath.Join(incomplete, "data")
	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		_ = r.Run(cleanupCtx, nil, io.Discard, "docker",
			"run", "--rm", "--network", "none", "--entrypoint", "find",
			"--mount", mountArg(staging, "/backup", false), image,
			"/backup", "-mindepth", "1", "-delete")
		_ = os.Remove(staging)
		_ = os.Remove(incomplete)
	}
	fail := func(err error) error {
		cleanup()
		if exists(incomplete) {
			return fmt.Errorf("%w; incomplete copy %s was left behind", err, incomplete)
		}
		return err
	}

	if err := os.Mkdir(staging, 0700); err != nil {
		return fail(err)
	}

	linkedNames := []string{"mail", "queue", "db", "letsencrypt", "certs", "config", "secrets"}
	linked := make(map[string]string)
	var links []string
	for _, name := range linkedNames {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fail(err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fail(err)
		}
		links = append(links, name)
		linked[name] = resolved
	}

	args := []string{
		"run", "--rm", "--init", "--network", "none", "--entrypoint", "sh",
		"--mount", mountArg(dir, "/source", true),
		"--mount", mountArg(staging, "/backup", false),
	}
	for _, name := range links {
		args = append(args, "--mount", mountArg(linked[name], filepath.Join("/linked", name), true))
	}
	args = append(args, image, "-c", copyScript, "sh")
	args = append(args, links...)
	if err := r.Run(ctx, nil, out, "docker", args...); err != nil {
		return fail(err)
	}
	if err := os.Chmod(staging, 0700); err != nil {
		return fail(err)
	}
	if err := os.Rename(staging, backup); err != nil {
		return fail(err)
	}
	if err := os.Remove(incomplete); err != nil {
		return fail(err)
	}
	return syncDir(filepath.Dir(backup)) // the state that names it is written next
}

// mountArg returns the value of --mount, which is a CSV record.
func mountArg(source, target string, readOnly bool) string {
	fields := []string{"type=bind", "source=" + source, "target=" + target}
	if readOnly {
		fields = append(fields, "readonly")
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(fields)
	w.Flush()
	return strings.TrimSuffix(buf.String(), "\n")
}
