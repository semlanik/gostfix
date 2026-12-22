package wizard

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// copyImage copies the data if the gostfix image doesn't exist.
const copyImage = "alpine:3.23"

// BackupDir returns the name of a backup next to dir.
func BackupDir(dir string, now time.Time) string {
	return filepath.Clean(dir) + "-" + now.Format("2006-01-02-150405") + "-backup"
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

const copyScript = `cp -a /source/. /backup/ || exit 1; for name; do rm "/backup/$name" && mkdir "/backup/$name" && cp -a "/linked/$name/." "/backup/$name/" || exit 1; done`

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
	return nil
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
