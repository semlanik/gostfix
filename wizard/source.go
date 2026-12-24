package wizard

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gostfix/internal/build"
)

// ownSource is what this wizard was built from.
//
//go:embed *.go master.cf
var ownSource embed.FS

var ErrOtherWizard = errors.New("this wizard was built from another gostfix")

// CheckSource returns ErrOtherWizard if the wizard doesn't belong to sourceDir:
// it would deploy it with the configuration of another version.
func CheckSource(sourceDir string) error {
	wizardDir := filepath.Join(sourceDir, "wizard")
	entries, err := os.ReadDir(wizardDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return checkSourceError(sourceDir, wizardDir)
		}
		return fmt.Errorf("read %s: %w", wizardDir, err)
	}

	ownEntries, err := ownSource.ReadDir(".")
	if err != nil {
		return fmt.Errorf("read embedded source: %w", err)
	}
	ownFiles := make(map[string]bool, len(ownEntries))
	for _, entry := range ownEntries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ownFiles[name] = true
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		want, err := ownSource.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", name, err)
		}
		path := filepath.Join(wizardDir, name)
		got, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return checkSourceError(sourceDir, path)
			}
			return fmt.Errorf("read %s: %w", path, err)
		}
		if !bytes.Equal(got, want) {
			return checkSourceError(sourceDir, path)
		}
	}

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if !ownFiles[name] {
			return checkSourceError(sourceDir, filepath.Join(wizardDir, name))
		}
	}

	versionPath := filepath.Join(sourceDir, "internal", "build", "version.go")
	version, format, err := parseVersion(versionPath)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			if errors.Is(err, fs.ErrNotExist) {
				return checkSourceError(sourceDir, versionPath)
			}
			return fmt.Errorf("read %s: %w", versionPath, err)
		}
		return checkSourceError(sourceDir, fmt.Sprintf("%s: %v", versionPath, err))
	}
	if version != build.Version || format != build.DataFormat {
		return checkSourceError(sourceDir, fmt.Sprintf(
			"version %q and data format %d (want %q and %d)",
			version, format, build.Version, build.DataFormat,
		))
	}
	return nil
}

func checkSourceError(sourceDir, detail string) error {
	return fmt.Errorf(
		"%w: %s; start the one of the source: cd %s && go run ./gostfixwizard",
		ErrOtherWizard, detail, ShellCommand([]string{sourceDir}),
	)
}
