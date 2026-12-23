package wizard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const composeQuestion = " config --format json"

// newBuildDocker answers what the checks of a new build ask.
type newBuildDocker struct {
	program    Build
	image      string // that compose starts
	config     string // instead of the answer with image
	containers string // lines of "docker ps"
	runs       string // image ID of every container
	fail       string // part of the command that fails
	failText   string
	hook       func(line string)
	lines      []string
	commands   [][]string
	stdin      []string // of every command
	cancelled  []bool   // the context of every command
}

func (d *newBuildDocker) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	command := append([]string{name}, args...)
	line := strings.Join(command, " ")
	d.lines, d.commands = append(d.lines, line), append(d.commands, command)
	input := []byte{}
	if stdin != nil {
		input, _ = io.ReadAll(stdin)
	}
	d.stdin = append(d.stdin, string(input))
	d.cancelled = append(d.cancelled, ctx.Err() != nil)
	if d.hook != nil {
		d.hook(line)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.fail != "" && strings.Contains(line, d.fail) {
		_, _ = io.WriteString(out, d.failText)
		return errCommand
	}
	switch {
	case strings.Contains(line, " -version -json"):
		_ = json.NewEncoder(out).Encode(d.program)
	case strings.HasSuffix(line, composeQuestion):
		if d.config != "" {
			_, _ = io.WriteString(out, d.config)
		} else {
			_, _ = io.WriteString(out, "{\n  \"services\": {\n    \"gostfix\": {\n      \"image\": \""+d.image+"\"\n    }\n  }\n}\n")
		}
	case strings.HasPrefix(line, "docker ps "):
		_, _ = io.WriteString(out, d.containers)
	case strings.HasPrefix(line, "docker inspect "):
		_, _ = io.WriteString(out, d.runs+"\n")
	case strings.HasPrefix(line, "docker image inspect "):
		_, _ = io.WriteString(out, "sha256:new\n")
	}
	return nil
}

func workingDocker(dir string) *newBuildDocker {
	return &newBuildDocker{program: newBuild, image: "gostfix:local", runs: "sha256:new",
		containers: "c1|running|gostfix|gostfix|False|" + dir + "\n"}
}

var composeWords = []string{"docker", "compose"}

func TestVerifyImage(t *testing.T) {
	d := workingDocker("/data")
	if err := VerifyImage(context.Background(), d, ImageNew, newBuild); err != nil {
		t.Fatal(err)
	}
	for name, program := range map[string]Build{
		"other commit":  {Version: newBuild.Version, Revision: "cccccccccccc", Format: newBuild.Format},
		"no commit":     {Version: newBuild.Version, Format: newBuild.Format},
		"other version": {Version: "9", Revision: newBuild.Revision, Format: newBuild.Format},
		"other format":  {Version: newBuild.Version, Revision: newBuild.Revision, Format: 7},
	} {
		d.program = program
		err := VerifyImage(context.Background(), d, ImageNew, newBuild)
		if err == nil || !strings.Contains(err.Error(), program.String()) || !strings.Contains(err.Error(), newBuild.String()) {
			t.Errorf("%s: %v", name, err)
		}
	}
	d = workingDocker("/data")
	d.fail, d.failText = "-version", "flag provided but not defined: -version\n"
	if err := VerifyImage(context.Background(), d, ImageNew, newBuild); !errors.Is(err, ErrNoVersion) {
		t.Errorf("no version: %v", err)
	}
}

func TestVerifyRunning(t *testing.T) {
	const good = "c1|running|gostfix|gostfix|False|/data\n"
	for name, tt := range map[string]struct {
		containers, runs, fail string
		asked                  string
		other, unknown         bool
	}{
		"right": {containers: good, runs: "sha256:new", asked: "c1"},
		"among others": {containers: "x1|running|gostfix|gostfix|False|/elsewhere\nx2|running|gostfix|gostfix|True|/data\n" +
			"x3|exited|gostfix|gostfix|False|/data\nx4|running|gostfix|mongo|False|/data\n" + good, runs: "sha256:new", asked: "c1"},
		"other image":  {containers: good, runs: "sha256:old", asked: "c1", other: true},
		"no container": {containers: "x3|exited|gostfix|gostfix|False|/data\n", runs: "sha256:old", unknown: true},
		"no list":      {containers: good, runs: "sha256:old", fail: "docker ps", unknown: true},
		"no answer":    {containers: good, runs: "sha256:old", fail: "docker inspect", asked: "c1", unknown: true},
		"empty answer": {containers: good, runs: "", asked: "c1", unknown: true},
	} {
		d := &newBuildDocker{containers: tt.containers, runs: tt.runs, fail: tt.fail}
		err := VerifyRunning(context.Background(), d, "/data", "sha256:new")
		if errors.Is(err, ErrOtherImage) != tt.other || (err != nil) != (tt.other || tt.unknown) {
			t.Errorf("%s: %v", name, err)
		}
		if tt.other && (!strings.Contains(err.Error(), "compose.override.yaml") || !strings.Contains(err.Error(), "COMPOSE_FILE")) {
			t.Errorf("%s: no reason in %v", name, err)
		}
		i := slices.IndexFunc(d.commands, func(c []string) bool { return c[1] == "inspect" })
		if tt.asked == "" {
			if i >= 0 {
				t.Errorf("%s: %q", name, d.lines)
			}
		} else if want := []string{"docker", "inspect", "--type", "container", "--format", "{{.Image}}", tt.asked}; i < 0 || !reflect.DeepEqual(d.commands[i], want) {
			t.Errorf("%s: %q, want %q", name, d.lines, want)
		}
	}
	if id, err := RunningImage(context.Background(), workingDocker("/data"), "/data"); err != nil || id != "sha256:new" {
		t.Errorf("RunningImage() = %q, %v", id, err)
	}
}

func TestVerifyComposeImage(t *testing.T) {
	answer := func(image string) string {
		return "{\n  \"name\": \"x\",\n  \"secret\": \"hidden-value\",\n  \"services\": {\n    \"gostfix\": {\n      \"image\": \"" + image + "\"\n    }\n  }\n}\n"
	}
	for name, tt := range map[string]struct {
		config, fail   string
		other, unknown bool
	}{
		"right":           {config: answer("gostfix:local")},
		"warning before":  {config: "time=\"x\" level=warning msg=\"a {b}\"\n" + answer("gostfix:local")},
		"warning after":   {config: answer("gostfix:local") + "level=warning msg=x\n"},
		"other":           {config: answer("gostfix:custom"), other: true},
		"other, warnings": {config: "WARN x\n" + answer("gostfix:custom") + "WARN {\n", other: true},
		"broken":          {config: "{\n  \"secret\": \"hidden-value\",\n  \"services\": [\n", unknown: true},
		"no JSON":         {config: "hidden-value\n", unknown: true},
		"no service":      {config: "{\n  \"services\": {}, \"secret\": \"hidden-value\"\n}\n", unknown: true},
		"fails":           {fail: composeQuestion, unknown: true},
	} {
		d := &newBuildDocker{config: tt.config, fail: tt.fail, failText: "hidden-value"}
		err := CheckComposeImage(context.Background(), d, composeWords, "/my data")
		if errors.Is(err, ErrOtherImage) != tt.other || (err != nil) != (tt.other || tt.unknown) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "hidden-value") {
			t.Errorf("%s: the error shows the configuration: %v", name, err)
		}
		if tt.other && (!strings.Contains(err.Error(), "gostfix:custom") || !strings.Contains(err.Error(), "compose.override.yaml") || !strings.Contains(err.Error(), "COMPOSE_FILE")) {
			t.Errorf("%s: %v", name, err)
		}
		if want := []string{"docker", "compose", "--project-directory", "/my data", "config", "--format", "json"}; len(d.commands) != 1 || !reflect.DeepEqual(d.commands[0], want) {
			t.Errorf("%s: %q", name, d.commands)
		}
	}
}

// labelRunner answers for the labels and the program of an image.
type labelRunner struct {
	labels, program string
	programErr      error
}

func (r labelRunner) Run(_ context.Context, _ io.Reader, out io.Writer, _ string, args ...string) error {
	if slices.Contains(args, "-version") {
		_, _ = io.WriteString(out, r.program)
		return r.programErr
	}
	_, _ = io.WriteString(out, r.labels)
	return nil
}

func TestInstalledBuild(t *testing.T) {
	const program = `{"version":"0.2.0","revision":"bbbbbbbbbbbb","format":1}`
	for name, tt := range map[string]struct {
		r    labelRunner
		want Build
		note []string // nil: none
	}{
		"both agree":    {labelRunner{"0.2.0|bbbbbbbbbbbb|1\n", program, nil}, newBuild, nil},
		"wrong label":   {labelRunner{"0.1.0|aaaaaaaaaaaa|1\n", program, nil}, newBuild, []string{oldBuild.String(), newBuild.String()}},
		"no labels":     {labelRunner{"||\n", program, nil}, newBuild, nil},
		"old program":   {labelRunner{"0.1.0|aaaaaaaaaaaa|1\n", "flag provided but not defined: -version\n", errCommand}, oldBuild, nil},
		"old, no label": {labelRunner{"||\n", "flag provided but not defined: -version\n", errCommand}, Build{}, nil},
		"broken":        {labelRunner{"0.1.0|aaaaaaaaaaaa|1\n", "exec format error\nsee --help\n", errCommand}, oldBuild, []string{"couldn't be asked", "exec format error; see --help"}},
	} {
		got, note := InstalledBuild(context.Background(), tt.r, ImageLocal)
		if got != tt.want || (note != "") != (tt.note != nil) {
			t.Errorf("%s: %+v, %q", name, got, note)
		}
		for _, part := range tt.note {
			if !strings.Contains(note, part) {
				t.Errorf("%s: the note misses %q: %q", name, part, note)
			}
		}
	}
}

func sourceIs(b Build) func(context.Context) (Build, error) {
	return func(context.Context) (Build, error) { return b, nil }
}

func TestBuildNew(t *testing.T) {
	o := testOptions(t)
	o.SourceDir = "/src/my mail"
	d := workingDocker(o.DataDir)
	asked := 0
	id, err := BuildNew(context.Background(), d, o, newBuild, func(context.Context) (Build, error) {
		asked = len(d.lines)
		return newBuild, nil
	}, io.Discard)
	if err != nil || id != "sha256:new" {
		t.Fatalf("%q, %v", id, err)
	}
	want := []string{"docker", "build", "-t", "gostfix:new",
		"--build-arg", "GOSTFIX_REVISION=" + newBuild.Revision,
		"--label", "org.gostfix.version=" + newBuild.Version, "--label", "org.gostfix.revision=" + newBuild.Revision, "--label", "org.gostfix.format=1",
		"-f", "/src/my mail/docker/gostfix.Dockerfile", "/src/my mail"}
	if !reflect.DeepEqual(d.commands[0], want) {
		t.Errorf("%q\nwant\n%q", d.commands[0], want)
	}
	if asked == 0 {
		t.Error("the source wasn't checked after the build")
	}
	if all := strings.Join(d.lines, "\n"); strings.Contains(all, "gostfix:local") || strings.Contains(all, "image rm") {
		t.Errorf("only gostfix:new may change:\n%s", all)
	}

	changed := newBuild
	changed.Revision += "+"
	for name, tt := range map[string]struct {
		change func(*newBuildDocker)
		source func(context.Context) (Build, error)
		want   string
	}{
		"build":          {func(d *newBuildDocker) { d.fail = "docker build" }, sourceIs(newBuild), "Build the gostfix image"},
		"program":        {func(d *newBuildDocker) { d.program = oldBuild }, sourceIs(newBuild), oldBuild.String()},
		"source changed": {func(*newBuildDocker) {}, sourceIs(changed), "the source changed"},
		"source fails":   {func(*newBuildDocker) {}, func(context.Context) (Build, error) { return Build{}, errCommand }, errCommand.Error()},
	} {
		d := workingDocker(o.DataDir)
		d.failText = "diagnostics of docker\n"
		tt.change(d)
		var out bytes.Buffer
		_, err := BuildNew(context.Background(), d, o, newBuild, tt.source, &out)
		if d.fail != "" && !strings.Contains(out.String(), "diagnostics of docker") {
			t.Errorf("%s: the output of the command is lost: %q", name, out.String())
		}
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", name, err)
		}
		if last := d.lines[len(d.lines)-1]; last != "docker image rm gostfix:new" {
			t.Errorf("%s: gostfix:new stays: %q", name, last)
		}
	}
}

func TestBuildNewCancelled(t *testing.T) {
	o := testOptions(t)
	for _, at := range []string{"docker build", "-version -json"} {
		ctx, cancel := context.WithCancel(context.Background())
		d := workingDocker(o.DataDir)
		d.hook = func(line string) {
			if strings.Contains(line, at) {
				cancel()
			}
		}
		if _, err := BuildNew(ctx, d, o, newBuild, sourceIs(newBuild), io.Discard); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", at, err)
		}
		i := slices.IndexFunc(d.lines, func(l string) bool { return strings.Contains(l, at) })
		// The cancelled context would keep Docker from removing the tag.
		if rest := d.lines[i+1:]; len(rest) != 1 || rest[0] != "docker image rm gostfix:new" || d.cancelled[i+1] {
			t.Errorf("%s: then %q, cancelled %v", at, rest, d.cancelled[i+1:])
		}
	}
}

func TestStartNew(t *testing.T) {
	o := deployOptions(t)
	d := workingDocker(o.DataDir)
	var out bytes.Buffer
	if err := StartNew(context.Background(), d, composeWords, o, "sha256:new", &out); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"docker", "compose", "--project-directory", o.DataDir}
	want := [][]string{{"docker", "tag", "sha256:new", "gostfix:local"}, {"docker", "image", "rm", "gostfix:new"},
		slices.Concat(prefix, []string{"config", "--format", "json"})}
	for _, step := range Steps(o) {
		want = append(want, slices.Concat(prefix, step.Args))
	}
	if len(d.commands) < len(want) || !reflect.DeepEqual(d.commands[:len(want)], want) {
		t.Fatalf("commands:\n%q\nwant:\n%q", d.commands, want)
	}
	for i, step := range Steps(o) {
		if !strings.Contains(out.String(), step.Title) {
			t.Errorf("the output misses %q", step.Title)
		}
		if got := d.stdin[len(want)-len(Steps(o))+i]; got != step.Stdin {
			t.Errorf("stdin of %q = %q", step.Title, got)
		}
	}
	if last := d.lines[len(d.lines)-1]; !strings.HasPrefix(last, "docker inspect ") {
		t.Errorf("the server wasn't checked: %q", last)
	}
	if strings.Contains(out.String(), "couldn't be checked") || strings.Contains(strings.Join(d.lines, "\n")+out.String(), o.User.Password) {
		t.Errorf("a note or the password:\n%s", out.String())
	}
}

func TestStartNewChecks(t *testing.T) {
	o := deployOptions(t)
	for name, tt := range map[string]struct {
		change  func(*newBuildDocker)
		other   bool
		started bool
		note    bool
		title   string // of the step that fails
	}{
		"override":           {change: func(d *newBuildDocker) { d.image = "gostfix:custom" }, other: true},
		"other image runs":   {change: func(d *newBuildDocker) { d.runs = "sha256:old" }, other: true, started: true},
		"compose can't tell": {change: func(d *newBuildDocker) { d.fail = composeQuestion }, started: true, note: true},
		"Docker can't tell":  {change: func(d *newBuildDocker) { d.fail = "docker inspect" }, started: true, note: true},
		"no gostfix:new":     {change: func(d *newBuildDocker) { d.fail = "image rm" }, started: true},
		"user":               {change: func(d *newBuildDocker) { d.fail = "user add" }, title: "Create the default user"},
	} {
		d := workingDocker(o.DataDir)
		d.failText = "diagnostics of docker\n"
		tt.change(d)
		var out bytes.Buffer
		err := StartNew(context.Background(), d, composeWords, o, "sha256:new", &out)
		if errors.Is(err, ErrOtherImage) != tt.other || (err != nil) != (tt.other || tt.title != "") {
			t.Errorf("%s: %v", name, err)
		}
		if tt.title != "" && !strings.Contains(out.String(), "diagnostics of docker") {
			t.Errorf("%s: the output of the command is lost: %q", name, out.String())
		}
		if tt.title != "" && (!errors.Is(err, errCommand) || !strings.Contains(err.Error(), tt.title)) {
			t.Errorf("%s: %v", name, err)
		}
		if started := strings.Contains(strings.Join(d.lines, "\n"), "--force-recreate"); started != tt.started {
			t.Errorf("%s: started = %v:\n%q", name, started, d.lines)
		}
		if strings.Contains(out.String(), "couldn't be checked") != tt.note {
			t.Errorf("%s: output\n%s", name, out.String())
		}
		if name == "override" && strings.Contains(strings.Join(d.lines, "\n"), " manage ") {
			t.Errorf("another gostfix worked on the data:\n%q", d.lines)
		}
	}
}

func TestStartNewIgnoresOptionalFailure(t *testing.T) {
	o := deployOptions(t)
	o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.org", AgreeTOS: true}
	d := workingDocker(o.DataDir)
	d.fail = "stop certbot"
	var out bytes.Buffer
	if err := StartNew(context.Background(), d, []string{"docker-compose"}, o, "sha256:new", &out); err != nil || !strings.Contains(out.String(), errCommand.Error()) {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(d.lines) < 3 || d.lines[2] != "docker-compose --project-directory "+o.DataDir+composeQuestion || strings.Contains(strings.Join(d.lines, "\n"), "docker compose") {
		t.Errorf("not with docker-compose: %q", d.lines)
	}
}

func TestStartNewCancelled(t *testing.T) {
	o := deployOptions(t)
	for _, at := range []string{"docker tag", composeQuestion, " manage ", "--force-recreate"} {
		ctx, cancel := context.WithCancel(context.Background())
		d := workingDocker(o.DataDir)
		d.hook = func(line string) {
			if strings.Contains(line, at) {
				cancel()
			}
		}
		if err := StartNew(ctx, d, composeWords, o, "sha256:new", io.Discard); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", at, err)
		}
		i := slices.IndexFunc(d.lines, func(l string) bool { return strings.Contains(l, at) })
		for _, line := range d.lines[i+1:] {
			if line != "docker image rm gostfix:new" { // tidying up is allowed
				t.Errorf("%s: continued with %q", at, line)
			}
		}
	}
}
