package wizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gostfix/internal/build"
)

func writeSource(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	wizardDir := filepath.Join(dir, "wizard")
	if err := os.MkdirAll(wizardDir, 0755); err != nil {
		t.Fatal(err)
	}
	entries, err := ownSource.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := ownSource.ReadFile(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wizardDir, entry.Name()), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeTestVersion(t, dir, build.Version, build.DataFormat)
	return dir
}

func writeTestVersion(t *testing.T, dir, version string, format int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "build"), 0755); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf("package build\n\nconst Version = %q\nconst DataFormat = %d\n", version, format)
	if err := os.WriteFile(filepath.Join(dir, "internal", "build", "version.go"), []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckSource(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*testing.T, string)
		wantErr bool
		want    string
	}{
		{name: "equal"},
		{name: "ignored files", change: func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "wizard", "extra_test.go"), "package wizard\n")
			writeTestFile(t, filepath.Join(dir, "wizard", "source_test.go"), "package wizard\n// changed\n")
			writeTestFile(t, filepath.Join(dir, "README"), "readme\n")
			if err := os.Mkdir(filepath.Join(dir, "wizard", "ignored"), 0755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "changed render.go", change: func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "wizard", "render.go"), "package wizard\n// changed\n")
		}, wantErr: true, want: "render.go"},
		{name: "changed master.cf", change: func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "wizard", "master.cf"), "changed\n")
		}, wantErr: true, want: "master.cf"},
		{name: "missing file", change: func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "wizard", "render.go")); err != nil {
				t.Fatal(err)
			}
		}, wantErr: true, want: "render.go"},
		{name: "additional go file", change: func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "wizard", "extra.go"), "package wizard\n")
		}, wantErr: true, want: "extra.go"},
		{name: "another version", change: func(t *testing.T, dir string) {
			writeTestVersion(t, dir, "other", build.DataFormat)
		}, wantErr: true, want: "other"},
		{name: "another format", change: func(t *testing.T, dir string) {
			writeTestVersion(t, dir, build.Version, build.DataFormat+1)
		}, wantErr: true, want: fmt.Sprint(build.DataFormat + 1)},
		{name: "missing directory", change: func(t *testing.T, dir string) {
			if err := os.RemoveAll(filepath.Join(dir, "wizard")); err != nil {
				t.Fatal(err)
			}
		}, wantErr: true, want: "wizard"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeSource(t)
			if tt.change != nil {
				tt.change(t, dir)
			}
			err := CheckSource(dir)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("CheckSource() error = %v", err)
				}
				return
			}
			if !errors.Is(err, ErrOtherWizard) {
				t.Fatalf("CheckSource() error = %v, want ErrOtherWizard", err)
			}
			command := "start the one of the source: cd " + ShellCommand([]string{dir}) + " && go run ./gostfixwizard"
			if !strings.Contains(err.Error(), command) {
				t.Errorf("CheckSource() error = %q, want it to contain %q", err, command)
			}
			if tt.want != "" && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("CheckSource() error = %q, want it to name %q", err, tt.want)
			}
		})
	}
}
