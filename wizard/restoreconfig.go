package wizard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// RestoreConfig replaces everything the wizard writes, except its state, with
// the files of backup. Mail, queue, database and certbot's files stay.
func RestoreConfig(backup, dir string) error {
	subdirs := []string{"config", "secrets", "certs"}

	for _, name := range subdirs {
		for _, root := range []string{dir, backup} {
			path := filepath.Join(root, name)
			if err := checkSubdir(root, name); err != nil {
				return fmt.Errorf("check %s: %w", path, err)
			}
		}
	}

	type restoreFile struct {
		data []byte
		mode os.FileMode
	}
	files := make(map[string]map[string]restoreFile, len(subdirs))
	for _, name := range subdirs {
		files[name] = make(map[string]restoreFile)
		path := filepath.Join(backup, name)
		entries, err := os.ReadDir(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("read %s: %w", path, err)
		}
		for _, entry := range entries {
			filePath := filepath.Join(path, entry.Name())
			info, err := os.Stat(filePath)
			if err != nil {
				return fmt.Errorf("stat %s: %w", filePath, err)
			}
			if info.IsDir() || !info.Mode().IsRegular() {
				continue
			}
			data, err := os.ReadFile(filePath)
			if err != nil {
				return fmt.Errorf("read %s: %w", filePath, err)
			}
			files[name][entry.Name()] = restoreFile{data: data, mode: info.Mode().Perm()}
		}
	}

	composePath := filepath.Join(backup, composeFile)
	composeInfo, err := os.Stat(composePath)
	if err != nil {
		return fmt.Errorf("stat %s: %w", composePath, err)
	}
	composeData, err := os.ReadFile(composePath)
	if err != nil {
		return fmt.Errorf("read %s: %w", composePath, err)
	}

	for _, name := range subdirs {
		if err := makeSubdir(dir, name); err != nil {
			return fmt.Errorf("make %s: %w", filepath.Join(dir, name), err)
		}
		for fileName, file := range files[name] {
			path := filepath.Join(dir, name, fileName)
			if err := replaceFile(path, file.data, file.mode); err != nil {
				return fmt.Errorf("replace %s: %w", path, err)
			}
		}
	}
	if err := replaceFile(filepath.Join(dir, composeFile), composeData, composeInfo.Mode().Perm()); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Join(dir, composeFile), err)
	}

	if !exists(filepath.Join(backup, stateFile)) {
		// The wizard moved settings to this file when it took over.
		path := filepath.Join(dir, overrideFile)
		data, err := os.ReadFile(filepath.Join(backup, overrideFile))
		if err == nil {
			err = replaceFile(path, data, 0644)
		} else if errors.Is(err, fs.ErrNotExist) {
			if err = os.Remove(path); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("restore %s: %w", path, err)
		}
	}

	for _, name := range subdirs {
		path := filepath.Join(dir, name)
		entries, err := os.ReadDir(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		for _, entry := range entries {
			if _, ok := files[name][entry.Name()]; ok || entry.IsDir() {
				continue
			}
			filePath := filepath.Join(path, entry.Name())
			if err := os.Remove(filePath); err != nil {
				return fmt.Errorf("remove %s: %w", filePath, err)
			}
		}
	}
	return nil
}
