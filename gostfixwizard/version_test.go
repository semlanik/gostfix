package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gostfix/internal/build"
	"gostfix/wizard"
)

// The variable of the caller would change what the wizard checks.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("COMPOSE_FILE")
	wizard.PortAnswers = func(int) bool { return false } // other servers of this machine
	checkPorts = func(wizard.Options, *wizard.Options) error { return nil }
	os.Exit(m.Run())
}

const customImage, customID = "gostfix:custom", "sha256:custom"

// override makes compose start another image, as compose.override.yaml does.
func (f *fakeDocker) override() {
	f.init()
	f.composes = customImage
	f.tags[customImage] = customID
	f.images[customID] = wizard.Build{Version: "custom"}
}

func (f *fakeDocker) has(part string) bool { return f.index(part) >= 0 }

// untouched checks that the server never stopped and nothing changed.
func untouched(t *testing.T, docker *fakeDocker, dir, before string, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, err.Error(), "Nothing was changed")
	if after := snapshot(t, filepath.Dir(dir)); after != before {
		t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
	}
	for _, part := range []string{"docker stop", "--force-recreate", " manage ", "docker pull"} {
		if docker.has(part) {
			t.Errorf("%q ran: %q", part, docker.commands)
		}
	}
	if docker.stopped || docker.tags["gostfix:local"] != imageID(installedBuild) || docker.tags["gostfix:new"] != "" {
		t.Errorf("stopped = %v, tags = %v", docker.stopped, docker.tags)
	}
}

// changingSource is b until the image is built, and other afterwards.
func changingSource(t *testing.T, docker *fakeDocker, b, other wizard.Build) {
	t.Helper()
	source(t, b)
	sourceBuild = func(context.Context, wizard.Runner, string) (wizard.Build, error) {
		if docker.has("docker build") {
			return other, nil
		}
		return b, nil
	}
}

func TestVersionOption(t *testing.T) {
	runner := &fakeRunner{}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-source", "/no/such/directory", "-version"}, strings.NewReader(""), &out, runner); err != nil {
		t.Fatal(err)
	}
	if want := "gostfixwizard " + build.ThisBuild().String() + fmt.Sprintf(", data format %d\n", build.DataFormat); out.String() != want || len(runner.commands) != 0 {
		t.Errorf("%q, want %q, commands %q", out.String(), want, runner.commands)
	}
}

func newInstallation(t *testing.T) (string, *fakeDocker) {
	dir := filepath.Join(t.TempDir(), "data")
	source(t, buildB)
	return dir, &fakeDocker{dir: dir}
}

func TestVersionNewInstallation(t *testing.T) {
	dir, docker := newInstallation(t)
	out, err := runWizard(t, docker, nil, firstRun(dir)...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker build -t gostfix:new --build-arg GOSTFIX_REVISION="+buildB.Revision, " gostfix:new -version -json",
		"docker tag "+imageID(buildB)+" gostfix:local", " config --format json", " manage ", "--force-recreate", "docker inspect --type container")
	if docker.runs != imageID(buildB) || docker.tags["gostfix:new"] != "" || strings.Contains(out, "couldn't be checked") {
		t.Errorf("runs %s, tags %v\n%s", docker.runs, docker.tags, out)
	}
}

func TestVersionNewInstallationFails(t *testing.T) {
	for name, tt := range map[string]struct {
		change  func(*testing.T, *fakeDocker)
		want    string
		tagged  bool // gostfix:local is the new image
		started bool
	}{
		"wrong image":    {func(_ *testing.T, d *fakeDocker) { d.wrongArg = true }, buildB.String(), false, false},
		"source changed": {func(t *testing.T, d *fakeDocker) { changingSource(t, d, buildB, buildC) }, "the source changed", false, false},
		"override":       {func(_ *testing.T, d *fakeDocker) { d.override() }, "compose.override.yaml", true, false},
		"other image runs": {func(_ *testing.T, d *fakeDocker) {
			d.init()
			d.images[customID], d.starts = buildB, customID // it even says the same
		}, "COMPOSE_FILE", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := newInstallation(t)
			tt.change(t, docker)
			out, err := runWizard(t, docker, nil, firstRun(dir)...)
			if err == nil {
				t.Fatalf("no error\n%s", out)
			}
			contains(t, err.Error(), tt.want, "Fix the problem and run gostfixwizard again", "your answers are kept")
			read(t, dir, "compose.yaml")
			if got := docker.tags["gostfix:local"] == imageID(buildB); got != tt.tagged || docker.tags["gostfix:new"] != "" {
				t.Errorf("tags = %v", docker.tags)
			}
			if docker.has("--force-recreate") != tt.started || docker.has(" manage ") != tt.started {
				t.Errorf("started = %v: %q", !tt.started, docker.commands)
			}
		})
	}
}

// clean answers the questions for a clean installation over dir.
func clean(t *testing.T, docker *fakeDocker, dir string, flags ...string) (string, error) {
	t.Helper()
	number := choice(t, docker, dir, "Create a new clean")
	docker.commands = nil
	return runWizard(t, docker, flags, append([]string{dir, number}, firstRun(dir)[1:]...)...)
}

func TestVersionNewClean(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	if out, err := clean(t, docker, dir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker build", " gostfix:new -version -json", "docker stop", "docker tag "+imageID(buildB)+" gostfix:local", "--force-recreate", "docker inspect --type container")
	if docker.runs != imageID(buildB) || len(backups(t, dir)) != 1 {
		t.Errorf("runs %s, backups %q", docker.runs, backups(t, dir))
	}
}

func TestVersionNewCleanRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*testing.T, *fakeDocker)
		want   string
		builds bool
	}{
		"wrong image":    {func(_ *testing.T, d *fakeDocker) { d.wrongArg = true }, buildB.String(), true},
		"source changed": {func(t *testing.T, d *fakeDocker) { changingSource(t, d, buildB, buildC) }, "the source changed", true},
		"COMPOSE_FILE": {func(t *testing.T, d *fakeDocker) {
			t.Setenv("COMPOSE_FILE", "/somewhere/compose.yaml")
			d.override()
		}, "COMPOSE_FILE", false},
		"no compose": {func(_ *testing.T, d *fakeDocker) {
			d.broken = func(c string) bool {
				return strings.HasPrefix(c, "docker compose version") || strings.HasPrefix(c, "docker-compose")
			}
		}, wizard.ErrNoCompose.Error(), false},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, buildB)
			number := choice(t, docker, dir, "Create a new clean")
			tt.change(t, docker)
			docker.commands = nil
			before := snapshot(t, filepath.Dir(dir))
			_, err := runWizard(t, docker, nil, append([]string{dir, number}, firstRun(dir)[1:]...)...)
			untouched(t, docker, dir, before, err)
			contains(t, err.Error(), tt.want)
			if docker.has("docker build") != tt.builds {
				t.Errorf("builds = %v: %q", !tt.builds, docker.commands)
			}
			for _, command := range docker.commands {
				if strings.HasSuffix(command, " config --format json") && strings.Contains(command, dir) {
					t.Errorf("the old directory was asked, it moves away: %q", command)
				}
			}
		})
	}
}

// The old override moves away together with the old data.
func TestVersionNewCleanIgnoresOldOverride(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	writeFile(t, filepath.Join(dir, "compose.override.yaml"), "x")
	docker.hook = func(string) {
		docker.composes = ""
		if _, err := os.Stat(filepath.Join(dir, "compose.override.yaml")); err == nil {
			docker.override()
		}
	}
	if out, err := clean(t, docker, dir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestVersionNewCleanBackupFails(t *testing.T) {
	t.Run("move", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can rename everything")
		}
		dir, docker := existing(t)
		source(t, buildB)
		parent := filepath.Dir(dir)
		number := choice(t, docker, dir, "Create a new clean")
		if err := os.Chmod(parent, 0555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(parent, 0755)
		out, err := runWizard(t, docker, nil, append([]string{dir, number}, firstRun(dir)[1:]...)...)
		if err == nil || docker.stopped || docker.tags["gostfix:local"] != imageID(installedBuild) || docker.tags["gostfix:new"] != "" {
			t.Errorf("%v, stopped = %v, tags = %v\n%s", err, docker.stopped, docker.tags, out)
		}
	})
	t.Run("write", func(t *testing.T) {
		dir, docker := existing(t)
		source(t, buildB)
		defer func(original func(string, []wizard.File) error) { writeFiles = original }(writeFiles)
		writeFiles = func(string, []wizard.File) error { return errors.New("disk full") }
		out, err := clean(t, docker, dir)
		if err == nil || docker.tags["gostfix:local"] != imageID(installedBuild) || docker.tags["gostfix:new"] != "" {
			t.Errorf("%v, tags = %v\n%s", err, docker.tags, out)
		}
	})
}

// The old installation is only in the backup then, so the error has to name it.
func TestVersionNewCleanOtherImage(t *testing.T) {
	for name, change := range map[string]func(*fakeDocker){
		"runs": func(d *fakeDocker) { d.images[customID], d.starts = buildB, customID },
		"override after the backup": func(d *fakeDocker) {
			d.hook = func(command string) {
				if strings.HasPrefix(command, "docker stop ") {
					d.override()
				}
			}
		},
	} {
		dir, docker := existing(t)
		source(t, buildB)
		docker.init()
		change(docker)
		out, err := clean(t, docker, dir)
		if !errors.Is(err, wizard.ErrOtherImage) {
			t.Fatalf("%s: err = %v\n%s", name, err, out)
		}
		contains(t, err.Error(), firstBackup(t, dir), "Fix the problem", "COMPOSE_FILE")
	}
}

func TestVersionNewCleanAborted(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	number := choice(t, docker, dir, "Create a new clean")
	docker.commands = nil
	before := snapshot(t, filepath.Dir(dir))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	docker.broken = func(command string) bool {
		if strings.Contains(command, "docker build") {
			cancel()
			return true
		}
		return false
	}
	var out strings.Builder
	in := strings.NewReader(strings.Join(append([]string{dir, number}, firstRun(dir)[1:]...), "\n") + "\n")
	if err := run(ctx, []string{"-accessible", "-source", ".."}, in, &out, docker); !errors.Is(err, wizard.ErrAborted) {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !docker.has("docker build") {
		t.Fatalf("aborted before the build: %q", docker.commands)
	}
	if docker.stopped || docker.has("docker stop") || docker.tags["gostfix:local"] != imageID(installedBuild) || snapshot(t, filepath.Dir(dir)) != before {
		t.Errorf("changed: %v, %q", docker.tags, docker.commands)
	}
}

func TestVersionUpdateWithoutCommit(t *testing.T) {
	dir, docker := existing(t)
	b := wizard.Build{Version: "0.2.0", Format: build.DataFormat}
	source(t, b)
	out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix to"), "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "gostfix is updated from "+installedBuild.String()+" to "+b.String()+".")
}

func TestVersionNewCleanWithoutStart(t *testing.T) {
	dir, docker := existing(t)
	out, err := clean(t, docker, dir, "-no-start")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.has("docker build") || docker.has("docker tag") {
		t.Errorf("built: %q", docker.commands)
	}
	contains(t, out, "docker build", "GOSTFIX_REVISION="+installedBuild.Revision)
}

func TestVersionUpdate(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.distance = "0\t16\n"
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "newer by 16 commits", "gostfix is updated from "+installedBuild.String()+" to "+buildB.String())
	inOrder(t, docker, "rev-list --left-right --count "+installedBuild.Revision+"..."+buildB.Revision+" --", " config --format json",
		"docker build -t gostfix:new --build-arg GOSTFIX_REVISION="+buildB.Revision, " gostfix:new -version -json", "docker stop", "/source",
		" gostfix:local", " config --format json", "--force-recreate", "docker inspect --type container")
	if strings.Contains(out, "couldn't be checked") {
		t.Errorf("a needless note:\n%s", out)
	}
}

func TestVersionUpdateRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*testing.T, *fakeDocker)
		wants  []string
	}{
		"wrong image":    {func(_ *testing.T, d *fakeDocker) { d.wrongArg = true }, []string{buildB.String()}},
		"source changed": {func(t *testing.T, d *fakeDocker) { changingSource(t, d, buildB, buildC) }, []string{"the source changed"}},
		"override":       {func(_ *testing.T, d *fakeDocker) { d.override() }, []string{customImage, "compose.override.yaml", "COMPOSE_FILE"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, buildB)
			tt.change(t, docker)
			before := snapshot(t, filepath.Dir(dir))
			_, err := runWizard(t, docker, nil, dir, "2", "y")
			untouched(t, docker, dir, before, err)
			contains(t, err.Error(), tt.wants...)
		})
	}
}

// Repair and change of settings replace the server too.
func TestVersionUpdateRefusedWithoutUpdate(t *testing.T) {
	for label, answers := range map[string][]string{
		"Restore what is missing": {"y"},
		"Change the settings":     {"", "", "", "8443", "", "", "", "", "", "", "", "", "", "y"},
	} {
		t.Run(label, func(t *testing.T) {
			dir, docker := existing(t)
			if err := os.Chmod(dir, 0755); err != nil { // something to restore
				t.Fatal(err)
			}
			number := choice(t, docker, dir, label)
			docker.override()
			docker.commands = nil
			before := snapshot(t, filepath.Dir(dir))
			_, err := runWizard(t, docker, nil, append([]string{dir, number}, answers...)...)
			untouched(t, docker, dir, before, err)
			contains(t, err.Error(), customImage)
		})
	}
}

// customCompose names another image in compose.yaml itself.
func customCompose(t *testing.T, dir string) {
	t.Helper()
	compose := read(t, dir, "compose.yaml")
	changed := strings.Replace(compose, "image: gostfix:local", "image: "+customImage, 1)
	if changed == compose {
		t.Fatal("compose.yaml doesn't name gostfix:local")
	}
	writeFile(t, filepath.Join(dir, "compose.yaml"), changed)
}

func TestVersionUpdateRepairsImage(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	customCompose(t, dir)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil || docker.runs != imageID(buildB) {
		t.Fatalf("%v, runs %s\n%s", err, docker.runs, out)
	}
	contains(t, read(t, dir, "compose.yaml"), "image: gostfix:local")
}

// The override only counts after compose.yaml was repaired. No gostfix worked on
// the data until then, so going back doesn't need all data.
func TestVersionUpdateOverrideAfterRepair(t *testing.T) {
	dir, docker := existing(t)
	source(t, format2)
	customCompose(t, dir)
	docker.override()
	out, err := runWizard(t, docker, nil, dir, "2", "y", "n")
	if !errors.Is(err, wizard.ErrOtherImage) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	contains(t, out, "Go back to")
	if docker.has(" manage ") || docker.has("--force-recreate") {
		t.Errorf("another gostfix worked on the data: %q", docker.commands)
	}
	if a := stateOf(t, dir).Attempt; a == nil || a.AllData {
		t.Errorf("attempt = %+v", a)
	}
}

// The next run plans with the state, so it has to have the answers of the files.
func TestVersionUpdateRefusalKeepsAnswers(t *testing.T) {
	dir, docker := existing(t)
	customCompose(t, dir)
	number := choice(t, docker, dir, "Change the settings")
	docker.override()
	out, err := runWizard(t, docker, nil, dir, number, "", "", "", "8443", "", "", "", "", "", "", "", "", "", "y", "n")
	if !errors.Is(err, wizard.ErrOtherImage) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	contains(t, read(t, dir, "compose.yaml"), "8443")
	if port := stateOf(t, dir).WebPort; port != 8443 {
		t.Errorf("the state has the port %d", port)
	}
}

// Ctrl+C before the start: no gostfix has worked on the data.
func TestVersionUpdateAbortedCheck(t *testing.T) {
	dir, docker := existing(t)
	source(t, format2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	docker.broken = func(command string) bool {
		if strings.HasSuffix(command, " config --format json") && docker.has("docker stop") {
			cancel()
			return true
		}
		return false
	}
	var out strings.Builder
	in := strings.NewReader(strings.Join([]string{dir, "2", "y", "y"}, "\n") + "\n")
	if err := run(ctx, []string{"-accessible", "-source", ".."}, in, &out, docker); !errors.Is(err, wizard.ErrAborted) {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if ctx.Err() == nil {
		t.Fatal("not aborted at the check")
	}
	if a := stateOf(t, dir).Attempt; a == nil || a.AllData {
		t.Errorf("attempt = %+v", a)
	}
}

func TestVersionUpdateOtherImageRuns(t *testing.T) {
	changed := buildB
	changed.Revision += "+" // equal versions prove nothing
	dir, docker := existing(t)
	source(t, changed)
	docker.init()
	docker.images[customID], docker.starts = changed, customID
	out, err := runWizard(t, docker, nil, dir, "2", "y", "n")
	if !errors.Is(err, wizard.ErrOtherImage) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	contains(t, out, "Go back to "+installedBuild.String())
	if s := stateOf(t, dir); s.Attempt == nil || *s.Installed != installedBuild {
		t.Errorf("state = %+v", s)
	}
}

// A healthy server that can't be checked isn't a failure.
func TestVersionUpdateNotKnown(t *testing.T) {
	for _, question := range []string{"docker inspect --type container", " config --format json"} {
		dir, docker := existing(t)
		source(t, buildB)
		docker.broken = func(command string) bool { return strings.Contains(command, question) }
		out, err := runWizard(t, docker, nil, dir, "2", "y")
		if err != nil || docker.runs != imageID(buildB) || *stateOf(t, dir).Installed != buildB {
			t.Errorf("%s: %v, runs %s", question, err, docker.runs)
		}
		contains(t, out, "couldn't be checked")
	}
}

// Images from before the option are known by their labels.
func TestVersionUpdateFromOldProgram(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.init()
	docker.silent = map[string]bool{imageID(installedBuild): true}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil || docker.runs != imageID(buildB) {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, installedBuild.String())
	if strings.Contains(out, "couldn't be asked") {
		t.Errorf("a needless note:\n%s", out)
	}
}

func TestVersionInstalledDirection(t *testing.T) {
	for name, tt := range map[string]struct{ distance, report, label, confirm string }{
		"older":   {"16\t0\n", "OLDER", "Replace gostfix by the older ", "gostfix is replaced by an OLDER version, from " + installedBuild.String() + " to " + buildB.String() + "."},
		"unknown": {"x\n", "It isn't known which one is newer", "Replace gostfix by ", "gostfix is replaced, from " + installedBuild.String() + " to " + buildB.String() + ". It isn't known which one is newer."},
		"ways":    {"1\t2\n", "different ways", "Replace gostfix by ", "gostfix is replaced, from " + installedBuild.String() + " to " + buildB.String() + ". This source lacks 1 commit of the installed one."},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, buildB)
			docker.distance = tt.distance
			out, err := runWizard(t, docker, nil, dir, "2", "n")
			if !errors.Is(err, wizard.ErrAborted) {
				t.Errorf("err = %v", err)
			}
			contains(t, out, tt.report, tt.label+buildB.String(), tt.confirm)
			if strings.Contains(out, "Update gostfix to") || strings.Contains(out, "is updated from") {
				t.Errorf("it is called an update:\n%s", out)
			}
		})
	}
}

func TestVersionInstalledWrongLabel(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.init()
	docker.programs = map[string]wizard.Build{imageID(installedBuild): buildC}
	before := snapshot(t, filepath.Dir(dir))
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "Installed:       "+buildC.String(), installedBuild.String())
	onlyRead(t, docker, filepath.Dir(dir), before)
}

func TestVersionInstalledOtherImageRuns(t *testing.T) {
	dir, docker := existing(t)
	docker.init()
	docker.images[customID], docker.runs = buildC, customID
	before := snapshot(t, filepath.Dir(dir))
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "Installed:       "+installedBuild.String(), buildC.String(), "compose.override.yaml", "COMPOSE_FILE")
	onlyRead(t, docker, filepath.Dir(dir), before)
}

const otherAfterBack = "with another image than"

// The old installation ran another image, because its compose.yaml said so.
// Going back restores exactly that, and it keeps running.
func TestVersionBackToOtherImage(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	customCompose(t, dir)
	docker.hook = func(string) {
		docker.composes = ""
		if data, _ := os.ReadFile(filepath.Join(dir, "compose.yaml")); strings.Contains(string(data), customImage) {
			docker.override()
		}
	}
	docker.breaks(buildB)
	out, err := runWizard(t, docker, nil, dir, "2", "y", "y")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "went back", otherAfterBack+" "+installedBuild.String(), "compose.override.yaml")
	if strings.Contains(err.Error(), "runs again\n") || strings.Contains(err.Error(), "Going back failed") {
		t.Errorf("err = %v", err)
	}
	if docker.stopped || docker.runs != customID || stateOf(t, dir).Attempt != nil {
		t.Errorf("stopped = %v, runs %s, attempt = %+v", docker.stopped, docker.runs, stateOf(t, dir).Attempt)
	}
}

func TestVersionBackByMenu(t *testing.T) {
	dir, docker := updated(t)
	out, err := goBack(t, docker, dir, "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, installedBuild.String()+" runs again")
	if strings.Contains(out, otherAfterBack) || strings.Contains(out, "compose.override.yaml") || strings.Contains(out, "couldn't be checked") {
		t.Errorf("a needless warning:\n%s", out)
	}
	inOrder(t, docker, "docker stop", "--force-recreate", "docker inspect --type container")
}

func TestVersionBackByMenuWarns(t *testing.T) {
	dir, docker := updated(t)
	docker.override()
	before := snapshot(t, filepath.Dir(dir))
	out, err := goBack(t, docker, dir, "n")
	if !errors.Is(err, wizard.ErrAborted) || snapshot(t, filepath.Dir(dir)) != before {
		t.Errorf("err = %v", err)
	}
	contains(t, out, customImage, "compose.override.yaml")

	out, err = goBack(t, docker, dir, "y")
	if err != nil || docker.stopped || docker.runs != customID {
		t.Fatalf("%v, stopped = %v, runs %s\n%s", err, docker.stopped, docker.runs, out)
	}
	contains(t, out, otherAfterBack+" "+installedBuild.String())
	if strings.Contains(out, installedBuild.String()+" runs again") {
		t.Errorf("a false success:\n%s", out)
	}
}

func TestVersionBackNotKnown(t *testing.T) {
	dir, docker := updated(t)
	docker.broken = func(command string) bool { return strings.Contains(command, "docker inspect --type container") }
	out, err := goBack(t, docker, dir, "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, installedBuild.String()+" runs again", "couldn't be checked")
}

func TestVersionMongoRefused(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	docker.override()
	before := snapshot(t, filepath.Dir(dir))
	_, err := updateMongoDB(t, docker, dir, "y")
	untouched(t, docker, dir, before, err)
	contains(t, err.Error(), customImage, "compose.override.yaml")
	docker.composes = ""
	mongoIs(t, docker, dir, "8", "8.3", "8.3")
}

func TestVersionMongoFinishRefused(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	failMongo(t, docker, dir, "--wait mongo")
	if _, err := updateMongoDB(t, docker, dir, "y", "n"); err == nil {
		t.Fatal("no error")
	}
	reboot(docker, false)
	number := choice(t, docker, dir, finishLabel)
	docker.override()
	docker.commands = nil
	before := snapshot(t, filepath.Dir(dir))
	_, err := runWizard(t, docker, nil, dir, number, "y")
	docker.stopped = false // it was before, too
	untouched(t, docker, dir, before, err)

	docker.composes = ""
	if out, err := runWizard(t, docker, nil, dir, number, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
}

func TestVersionMongoOtherImageRuns(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	docker.init()
	docker.images[customID], docker.starts = installedBuild, customID
	out, err := updateMongoDB(t, docker, dir, "y", "n")
	if !errors.Is(err, wizard.ErrOtherImage) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	contains(t, out, "Go back to")
}

// An override appears during the update, which fails for another reason.
func TestVersionMongoBackToOtherImage(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	failMongo(t, docker, dir, "--wait mongo")
	docker.hook = func(command string) {
		if strings.Contains(command, "cp -a /source/. /backup/") {
			docker.override()
		}
	}
	out, err := updateMongoDB(t, docker, dir, "y", "y")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "went back", otherAfterBack)
	mongoIs(t, docker, dir, "8", "8.3", "8.3")
	if docker.runs != customID {
		t.Errorf("runs %s", docker.runs)
	}
}
