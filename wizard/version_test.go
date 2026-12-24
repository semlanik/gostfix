package wizard

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type versionRunner struct {
	commands []string
	outputs  map[string]string
	errs     map[string]error
}

func (r *versionRunner) Run(_ context.Context, _ io.Reader, out io.Writer, name string, args ...string) error {
	line := name + " " + strings.Join(args, " ")
	r.commands = append(r.commands, line)
	if r.outputs != nil {
		_, _ = out.Write([]byte(r.outputs[line]))
	}
	return r.errs[line]
}

func TestBuild(t *testing.T) {
	tests := []struct {
		name   string
		build  Build
		str    string
		known  bool
		format int
	}{
		{"empty", Build{}, "unknown", false, 1},
		{"version", Build{Version: "1.2.3"}, "1.2.3", false, 1},
		{"known", Build{Version: "1.2.3", Revision: "abc", Format: 2}, "1.2.3 (abc)", true, 2},
		{"dirty", Build{Version: "1.2.3", Revision: "abc+"}, "1.2.3 (abc+)", false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.build.String(); got != tt.str {
				t.Fatalf("String() = %q, want %q", got, tt.str)
			}
			if got := tt.build.Known(); got != tt.known {
				t.Fatalf("Known() = %v, want %v", got, tt.known)
			}
			if got := tt.build.DataFormat(); got != tt.format {
				t.Fatalf("DataFormat() = %d, want %d", got, tt.format)
			}
		})
	}
}

func TestSourceBuild(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "internal", "build", "version.go")
	source := "package build\nconst (\n Version = \"1.2.3\"\n DataFormat = 2\n)\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	if version, format, err := parseVersion(path); err != nil || version != "1.2.3" || format != 2 {
		t.Fatalf("parseVersion() = %q, %d, %v", version, format, err)
	}
	r := &versionRunner{outputs: map[string]string{
		"git -c safe.directory=" + dir + " -C " + dir + " rev-parse --short=12 HEAD":                   "abc123\n",
		"git -c safe.directory=" + dir + " -C " + dir + " status --porcelain -z --untracked-files=all": "",
	}}
	got, err := SourceBuild(context.Background(), r, dir)
	if err != nil || got != (Build{Version: "1.2.3", Revision: "abc123", Format: 2}) {
		t.Fatalf("SourceBuild() = %+v, %v", got, err)
	}
	if len(r.commands) != 2 {
		t.Fatalf("commands = %v", r.commands)
	}

	head, status := "git -c safe.directory="+dir+" -C "+dir+" rev-parse --short=12 HEAD", "git -c safe.directory="+dir+" -C "+dir+" status --porcelain -z --untracked-files=all"
	failed := errors.New("failed")
	for name, tt := range map[string]struct {
		status string
		errs   map[string]error
		want   string
	}{
		"uncommitted changes": {" M main.go\x00", nil, "abc123+"},
		"unknown changes":     {"", map[string]error{status: failed}, "abc123+"},
		"no git":              {"", map[string]error{head: failed, status: failed}, ""},
	} {
		r := &versionRunner{outputs: map[string]string{head: "abc123\n", status: tt.status}, errs: tt.errs}
		if got, err := SourceBuild(context.Background(), r, dir); err != nil || got.Revision != tt.want || got.Version != "1.2.3" {
			t.Errorf("%s: %+v, %v, want revision %q", name, got, err, tt.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SourceBuild(ctx, &versionRunner{errs: map[string]error{head: failed}}, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}

	for _, tt := range []struct {
		source  string
		wantErr bool
	}{
		{"package build\nconst Version = \"1.2.3\"\n", false},
		{"package build\nconst Version = 1\n", true},
		{"package build\nconst Version = \"1\"\nconst DataFormat = \"2\"\n", true},
		{"package build\nconst Version = \"1\"\nconst DataFormat = 0\n", true},
	} {
		if err := os.WriteFile(path, []byte(tt.source), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := parseVersion(path)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseVersion(%q) error = %v, wantErr %v", tt.source, err, tt.wantErr)
		}
	}
	if err := os.WriteFile(path, []byte("package build\nconst Version = \"1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, format, err := parseVersion(path); err != nil || format != 1 {
		t.Errorf("a source from before the data format: %d, %v", format, err)
	}
	if _, _, err := parseVersion(filepath.Join(dir, "missing")); err == nil {
		t.Error("parseVersion missing file: expected error")
	}
}

func TestImageBuild(t *testing.T) {
	const format = `{{index .Config.Labels "org.gostfix.version"}}|{{index .Config.Labels "org.gostfix.revision"}}|{{index .Config.Labels "org.gostfix.format"}}`
	cmd := "docker image inspect --format " + format + " image"
	r := &versionRunner{outputs: map[string]string{cmd: "1.2.3|abc|2\n"}}
	got, err := ImageBuild(context.Background(), r, "image")
	if err != nil || got != (Build{Version: "1.2.3", Revision: "abc", Format: 2}) {
		t.Fatalf("ImageBuild() = %+v, %v", got, err)
	}
	r.outputs[cmd] = "|abc|"
	if got, err = ImageBuild(context.Background(), r, "image"); err != nil || got != (Build{}) {
		t.Fatalf("empty version = %+v, %v", got, err)
	}
	r.outputs[cmd] = "1|abc|bad"
	if _, err = ImageBuild(context.Background(), r, "image"); err == nil {
		t.Error("invalid format: expected error")
	}
	r.outputs[cmd] = "1|abc"
	if _, err = ImageBuild(context.Background(), r, "image"); err == nil {
		t.Error("wrong field count: expected error")
	}
	r.errs = map[string]error{cmd: errors.New("inspect failed")}
	r.outputs[cmd] = " details \n"
	if _, err = ImageBuild(context.Background(), r, "image"); err == nil || !strings.Contains(err.Error(), "details") {
		t.Fatalf("command error = %v", err)
	}
}

func TestImageID(t *testing.T) {
	const inspect = "docker image inspect --format {{.Id}} image"
	r := &versionRunner{outputs: map[string]string{inspect: " id123\n"}}
	if id, err := ImageID(context.Background(), r, "image"); err != nil || id != "id123" {
		t.Fatalf("ImageID() = %q, %v", id, err)
	}
	r.errs = map[string]error{inspect: errors.New("missing"), "docker info": errors.New("daemon")}
	if _, err := ImageID(context.Background(), r, "image"); err == nil || !strings.Contains(err.Error(), "daemon") {
		t.Fatalf("ImageID() error = %v", err)
	}
	delete(r.errs, "docker info")
	if id, err := ImageID(context.Background(), r, "image"); err != nil || id != "" {
		t.Fatalf("missing ImageID() = %q, %v", id, err)
	}
}

func TestTagImage(t *testing.T) {
	r := &versionRunner{errs: map[string]error{"docker tag id tag": errors.New("failed")}, outputs: map[string]string{"docker tag id tag": " output \n"}}
	if err := TagImage(context.Background(), r, "id", "tag"); err == nil || !strings.Contains(err.Error(), "output") {
		t.Fatalf("TagImage() error = %v", err)
	}
	if len(r.commands) != 1 || r.commands[0] != "docker tag id tag" {
		t.Fatalf("commands = %v", r.commands)
	}
}

func TestUntagImage(t *testing.T) {
	r := &versionRunner{}
	if err := UntagImage(context.Background(), r, "tag"); err != nil {
		t.Fatalf("UntagImage() error = %v", err)
	}
	if len(r.commands) != 1 || r.commands[0] != "docker image rm tag" {
		t.Fatalf("commands = %v", r.commands)
	}
}
