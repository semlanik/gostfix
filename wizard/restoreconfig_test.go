package wizard

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func restoreMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func writeRestoreFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	restoreMust(t, os.MkdirAll(filepath.Dir(path), 0o755))
	restoreMust(t, os.WriteFile(path, []byte(data), mode))
	restoreMust(t, os.Chmod(path, mode))
}

func restoreSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	states := make(map[string]string)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}
		state := info.Mode().String()
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			state += ":" + string(data)
		} else if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			state += ":" + link
		}
		states[rel] = state
		return nil
	})
	restoreMust(t, err)
	return states
}

func requireRestoreFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	got, err := os.ReadFile(path)
	restoreMust(t, err)
	info, err := os.Stat(path)
	restoreMust(t, err)
	if string(got) != data || info.Mode().Perm() != mode {
		t.Fatalf("%s = %q, mode %o; want %q, mode %o", path, got, info.Mode().Perm(), data, mode)
	}
}

func TestRestoreConfig(t *testing.T) {
	t.Run("changed files return with content and mode", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		files := map[string]struct {
			data string
			mode os.FileMode
		}{"config/app.conf": {"new", 0o640}, "secrets/token": {"secret", 0o600}, "certs/cert.pem": {"cert", 0o644}, composeFile: {"new compose", 0o644}}
		for path, file := range files {
			writeRestoreFile(t, filepath.Join(backup, path), file.data, file.mode)
			writeRestoreFile(t, filepath.Join(dir, path), "old", 0o600)
		}
		before := restoreSnapshot(t, backup)
		restoreMust(t, RestoreConfig(backup, dir))
		for path, file := range files {
			requireRestoreFile(t, filepath.Join(dir, path), file.data, file.mode)
		}
		if after := restoreSnapshot(t, backup); !reflect.DeepEqual(after, before) {
			t.Fatal("backup changed")
		}
	})

	t.Run("hand-written installation", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		path := filepath.Join(dir, overrideFile)
		writeRestoreFile(t, path, "moved", 0o644)
		restoreMust(t, RestoreConfig(backup, dir))
		if exists(path) {
			t.Error("the settings that were moved are there twice")
		}
		writeRestoreFile(t, filepath.Join(backup, overrideFile), "own", 0o644)
		restoreMust(t, RestoreConfig(backup, dir))
		requireRestoreFile(t, path, "own", 0o644)
	})

	t.Run("override of the user stays", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		writeRestoreFile(t, filepath.Join(backup, stateFile), "{}", 0o600)
		path := filepath.Join(dir, overrideFile)
		writeRestoreFile(t, path, "own", 0o644)
		restoreMust(t, RestoreConfig(backup, dir))
		requireRestoreFile(t, path, "own", 0o644)
	})

	t.Run("files absent from backup are removed", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, "config", "keep"), "keep", 0o644)
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		for _, subdir := range []string{"config", "secrets", "certs"} {
			writeRestoreFile(t, filepath.Join(dir, subdir, "old"), "old", 0o644)
		}
		restoreMust(t, RestoreConfig(backup, dir))
		for _, subdir := range []string{"config", "secrets", "certs"} {
			if _, err := os.Stat(filepath.Join(dir, subdir, "old")); !os.IsNotExist(err) {
				t.Fatalf("%s/old still exists or stat failed unexpectedly: %v", subdir, err)
			}
		}
	})

	t.Run("missing subdirectory in dir is created", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, "config", "app.conf"), "new", 0o640)
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		restoreMust(t, RestoreConfig(backup, dir))
		requireRestoreFile(t, filepath.Join(dir, "config", "app.conf"), "new", 0o640)
	})

	t.Run("missing secrets in backup removes dir files", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		writeRestoreFile(t, filepath.Join(dir, "secrets", "old"), "old", 0o600)
		restoreMust(t, RestoreConfig(backup, dir))
		if _, err := os.Stat(filepath.Join(dir, "secrets", "old")); !os.IsNotExist(err) {
			t.Fatalf("secret was not removed: %v", err)
		}
	})

	t.Run("unrelated entries stay", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		writeRestoreFile(t, filepath.Join(backup, "config", "olddir", "nested"), "a directory of the user", 0o644)
		files := map[string]string{"mail/message": "mail", "letsencrypt/account": "account", stateFile: "state", "config/keepdir/nested": "nested"}
		for path, data := range files {
			writeRestoreFile(t, filepath.Join(dir, path), data, 0o644)
		}
		restoreMust(t, RestoreConfig(backup, dir))
		for path, data := range files {
			requireRestoreFile(t, filepath.Join(dir, path), data, 0o644)
		}
	})

	t.Run("linked file", func(t *testing.T) {
		backup, dir := t.TempDir(), t.TempDir()
		target := filepath.Join(t.TempDir(), "cert")
		writeRestoreFile(t, target, "cert", 0o644)
		writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
		restoreMust(t, os.Mkdir(filepath.Join(backup, "certs"), 0o700))
		restoreMust(t, os.Symlink(target, filepath.Join(backup, "certs", "cert.pem")))
		restoreMust(t, RestoreConfig(backup, dir))
		requireRestoreFile(t, filepath.Join(dir, "certs", "cert.pem"), "cert", 0o644)
	})

	for _, tc := range []struct {
		name                      string
		missingCompose, linkInDir bool
		linkInBackup              bool
	}{{"missing compose", true, false, false}, {"link in dir", false, true, false}, {"link in backup", false, false, true}} {
		t.Run(tc.name+" is an error and changes nothing", func(t *testing.T) {
			backup, dir := t.TempDir(), t.TempDir()
			writeRestoreFile(t, filepath.Join(backup, "config", "new"), "new", 0o644)
			writeRestoreFile(t, filepath.Join(dir, "config", "old"), "old", 0o644)
			if !tc.missingCompose {
				writeRestoreFile(t, filepath.Join(backup, composeFile), "compose", 0o644)
				writeRestoreFile(t, filepath.Join(dir, composeFile), "compose", 0o644)
			}
			for _, root := range []string{backup, dir} {
				linked := tc.linkInDir && root == dir || tc.linkInBackup && root == backup
				if !linked {
					continue
				}
				restoreMust(t, os.RemoveAll(filepath.Join(root, "config")))
				restoreMust(t, os.Mkdir(filepath.Join(root, "actual"), 0o755))
				restoreMust(t, os.Symlink("actual", filepath.Join(root, "config")))
			}
			beforeDir, beforeBackup := restoreSnapshot(t, dir), restoreSnapshot(t, backup)
			if err := RestoreConfig(backup, dir); err == nil {
				t.Fatal("expected an error")
			}
			if after := restoreSnapshot(t, dir); !reflect.DeepEqual(after, beforeDir) {
				t.Fatal("dir changed after error")
			}
			if after := restoreSnapshot(t, backup); !reflect.DeepEqual(after, beforeBackup) {
				t.Fatal("backup changed after error")
			}
		})
	}
}
