package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gostfix/internal/build"
	"gostfix/wizard"
)

var (
	buildB = wizard.Build{Version: "0.2.0", Revision: "222222222222", Format: build.DataFormat}
	buildC = wizard.Build{Version: "0.3.0", Revision: "333333333333", Format: build.DataFormat}
	// format2 can't use the data of the others.
	format2 = wizard.Build{Version: "0.4.0", Revision: "444444444444", Format: build.DataFormat + 1}
)

// source makes the wizard run from a checkout of another gostfix.
func source(t *testing.T, b wizard.Build) {
	t.Helper()
	original := sourceBuild
	t.Cleanup(func() { sourceBuild = original })
	sourceBuild = func(context.Context, wizard.Runner, string) (wizard.Build, error) { return b, nil }
}

type savedState struct {
	WebPort           int
	Installed         *wizard.Build
	Attempt, Previous *wizard.Recovery
}

func stateOf(t *testing.T, dir string) savedState {
	t.Helper()
	var s savedState
	data, err := os.ReadFile(filepath.Join(dir, "gostfixwizard.json"))
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func read(t *testing.T, elem ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Error(err)
	}
	return string(data)
}

// configuration returns everything that has to come back with the old version.
func configuration(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{"compose.yaml": read(t, dir, "compose.yaml")}
	for _, pattern := range []string{"config/*", "secrets/*", "certs/*"} {
		names, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, name := range names {
			files[strings.TrimPrefix(name, dir)] = read(t, name)
		}
	}
	return files
}

func sameConfiguration(t *testing.T, want, got map[string]string) {
	t.Helper()
	for name := range want {
		if want[name] != got[name] {
			t.Errorf("%s is\n%q\nwant\n%q", name, got[name], want[name])
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s is left", name)
		}
	}
}

// onlyRead makes sure that nothing happened.
func onlyRead(t *testing.T, docker *fakeDocker, parent, before string) {
	t.Helper()
	if after := snapshot(t, parent); after != before {
		t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
	}
	for _, command := range docker.commands {
		if !readOnly.MatchString(command) {
			t.Errorf("unexpected command %q", command)
		}
	}
}

// startedAgain makes sure that the server was stopped, and that it runs as before.
func startedAgain(t *testing.T, docker *fakeDocker, runs string) {
	t.Helper()
	inOrder(t, docker, "docker stop", "docker start")
	if docker.stopped || docker.index("--force-recreate") >= 0 || docker.index("migrate") >= 0 || docker.runs != runs {
		t.Errorf("runs %s, stopped %v, commands = %q", docker.runs, docker.stopped, docker.commands)
	}
}

// goBackWithoutDatabase answers that the external database isn't restored: only the
// copy of the backup is new then.
func goBackWithoutDatabase(t *testing.T, docker *fakeDocker, dir string) {
	t.Helper()
	parent, runs := filepath.Dir(dir), docker.runs
	before, names := snapshot(t, parent), backups(t, dir)
	state := filepath.Join(dir, "gostfixwizard.json")
	info, err := os.Stat(state)
	if err != nil {
		t.Fatal(err)
	}
	docker.commands = nil
	out, err := goBack(t, docker, dir, "y", "")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("went back without the database: %v\n%s", err, out)
	}
	contains(t, out, "db.example.net", "The mail server is stopped, restore the database now", `"no" starts the mail server again`, "to its state of "+stoppedAt(*stateOf(t, dir).Previous))
	startedAgain(t, docker, runs)
	if len(backups(t, dir)) != len(names)+1 {
		t.Error("asked before the copy was made, which can fail")
	}
	for _, name := range backups(t, dir) {
		if !slices.Contains(names, name) {
			contains(t, out, name+" is only a copy of the backup")
			if err := os.RemoveAll(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Chtimes(state, time.Time{}, info.ModTime()); err != nil { // written twice, with the same content
		t.Fatal(err)
	}
	if after := snapshot(t, parent); after != before {
		t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
	}
}

// updated returns an installation that was updated from installedBuild to buildB.
func updated(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir, docker := existing(t)
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.runs != imageID(buildB) {
		t.Fatalf("the update runs %s", docker.runs)
	}
	docker.commands = nil
	return dir, docker
}

func (f *fakeDocker) breaks(b wizard.Build) {
	f.init()
	f.broken = func(command string) bool {
		return strings.Contains(command, "--force-recreate") && f.tags["gostfix:local"] == imageID(b)
	}
}

func firstBackup(t *testing.T, dir string) string {
	t.Helper()
	names := backups(t, dir)
	if len(names) == 0 {
		t.Fatal("no backup")
	}
	return names[0]
}

func inOrder(t *testing.T, docker *fakeDocker, parts ...string) {
	t.Helper()
	commands := docker.commands
	for _, part := range parts {
		i := slices.IndexFunc(commands, func(c string) bool { return strings.Contains(c, part) })
		if i < 0 {
			t.Fatalf("%q is missing or too early, expected the order %q in\n%s", part, parts, strings.Join(docker.commands, "\n"))
		}
		commands = commands[i+1:]
	}
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

func TestUpdateUpToDate(t *testing.T) {
	dir, docker := existing(t)
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "gostfix is up to date", installedBuild.String())
	if strings.Contains(out, "Update gostfix") {
		t.Errorf("offers an update to the same version:\n%s", out)
	}
	if s := stateOf(t, dir); s.Installed == nil || *s.Installed != installedBuild || s.Attempt != nil || s.Previous != nil {
		t.Errorf("state after the first installation: %+v", s)
	}
}

func TestUpdate(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	before := stateOf(t, dir)
	var stopped time.Time
	docker.hook = func(command string) {
		if strings.HasPrefix(command, "docker build") && docker.stopped {
			t.Error("the server is down during the build")
		}
		if strings.HasPrefix(command, "docker stop") {
			stopped = time.Now().Truncate(time.Second)
		}
		if strings.HasPrefix(command, "docker tag") && docker.tags["gostfix:local"] == imageID(installedBuild) || strings.Contains(command, "--force-recreate") {
			want := wizard.Recovery{Origin: wizard.OriginWizard, Build: installedBuild, ImageID: imageID(installedBuild), Backup: firstBackup(t, dir)}
			s := stateOf(t, dir)
			if s.Attempt != nil {
				want.Stopped = s.Attempt.Stopped
			}
			if s.Attempt == nil || s.Attempt.Stopped.Before(stopped) || *s.Attempt != want {
				t.Errorf("a crash before %q would lose the way back: %+v", command, s.Attempt)
			}
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	question := strings.Index(out, "Write the configuration")
	if question < 0 {
		t.Fatalf("not asked:\n%s", out)
	}
	for _, build := range []wizard.Build{installedBuild, buildB} {
		if !strings.Contains(out[:question], build.String()) {
			t.Errorf("%s isn't shown before the question", build)
		}
	}
	contains(t, out[:question], "from "+installedBuild.String()+" to "+buildB.String(), "will be stopped")
	inOrder(t, docker, "docker build -t gostfix:new", "docker stop", "/source", "docker tag", "--force-recreate")
	if docker.index("migrate") >= 0 || docker.index("user add") >= 0 {
		t.Errorf("the data has the same format and the user exists: %q", docker.commands)
	}

	backup := oneBackup(t, dir, out)
	s := stateOf(t, dir)
	want := wizard.Recovery{Origin: wizard.OriginWizard, Build: installedBuild, ImageID: imageID(installedBuild), Backup: backup}
	if s.Previous != nil {
		want.Stopped = s.Previous.Stopped
	}
	if s.Attempt != nil || s.Previous == nil || *s.Previous != want || s.Installed == nil || *s.Installed != buildB || s.WebPort != before.WebPort {
		t.Errorf("state = %+v, Previous = %+v", s, s.Previous)
	}
	if docker.runs != imageID(buildB) || docker.tags["gostfix:local"] != imageID(buildB) || docker.tags["gostfix:previous"] != imageID(installedBuild) || len(docker.tags) != 2 {
		t.Errorf("runs %s, tags = %v", docker.runs, docker.tags)
	}
	if read(t, dir, "mail", "alice") != "mail" || read(t, dir, "db", "WiredTiger") != "users" {
		t.Error("the data was changed")
	}
}

// The names have seconds, and a run may follow at once.
func TestUpdateFindsFreeBackupName(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	taken := map[string]bool{}
	for i := range 30 {
		name := wizard.BackupDir(dir, time.Now().Add(time.Duration(i)*time.Second))
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		taken[name] = true
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	backup := stateOf(t, dir).Previous.Backup
	if strings.Count(out, backup) < 2 {
		t.Errorf("%s isn't mentioned before and after:\n%s", backup, out)
	}
	if taken[backup] || !backupName.MatchString(backup) || read(t, backup, "mail", "alice") != "mail" {
		t.Errorf("backup = %s", backup)
	}
	for name := range taken {
		if strings.Contains(out, name) {
			t.Errorf("announced %s, which belongs to another backup", name)
		}
		if entries, err := os.ReadDir(name); err != nil || len(entries) != 0 {
			t.Errorf("%s was used: %v, %v", name, entries, err)
		}
	}
}

func TestUpdateNothingWithoutConfirmation(t *testing.T) {
	for name, answers := range map[string][]string{
		"update": {"2", "n"},
		"change": {"3", "", "", "", "8443", "", "", "", "", "", "", "", "", "", "n"},
	} {
		dir, docker := existing(t)
		source(t, buildB)
		parent := filepath.Dir(dir)
		before := snapshot(t, parent)
		if out, err := runWizard(t, docker, nil, append([]string{dir}, answers...)...); !errors.Is(err, wizard.ErrAborted) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		onlyRead(t, docker, parent, before)
	}
}

// A change of the settings from another source replaces the image too.
func TestUpdateByChange(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	out, err := runWizard(t, docker, nil, dir, "3", "", "", "", "8443", "", "", "", "", "", "", "", "", "", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "from "+installedBuild.String()+" to "+buildB.String())
	inOrder(t, docker, "docker build -t gostfix:new", "docker stop", "/source", "--force-recreate")
	if s := stateOf(t, dir); s.WebPort != 8443 || s.Previous == nil || s.Previous.ImageID != imageID(installedBuild) {
		t.Errorf("state = %+v", s)
	}
}

// "Restore" isn't offered with another build, the update repairs too.
func TestUpdateRestoresMissing(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	if err := os.Remove(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "Restore what is missing") {
		t.Errorf("restore would replace the image without saying so:\n%s", out)
	}
	contains(t, read(t, dir, "compose.yaml"), "gostfix:local")
}

func TestUpdateMigrates(t *testing.T) {
	dir, docker := existing(t)
	source(t, format2)
	docker.hook = func(command string) {
		if strings.Contains(command, "manage migrate") {
			if s := stateOf(t, dir); s.Attempt == nil || !s.Attempt.AllData {
				t.Errorf("an interruption now would leave converted data unnoticed: %+v", s.Attempt)
			}
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker stop", "/source", "docker tag", "manage migrate", "--force-recreate")
	if s := stateOf(t, dir); s.Previous == nil || !s.Previous.AllData || s.Previous.External {
		t.Errorf("Previous = %+v", s.Previous)
	}
}

func TestUpdateMigratesExternalDatabase(t *testing.T) {
	for _, answer := range []string{"n", ""} {
		dir := existingExternal(t)
		docker := &fakeDocker{dir: dir}
		source(t, format2)
		before := snapshot(t, filepath.Dir(dir))
		out, err := runWizard(t, docker, nil, dir, "2", "y", answer)
		if !errors.Is(err, wizard.ErrAborted) {
			t.Errorf("answer %q: %v\n%s", answer, err, out)
		}
		contains(t, out, "db.example.net", "your own backup")
		// Asked too early, somebody could change the mails after the backup.
		if summary, question := strings.Index(out, "until then no mail is received"), strings.Index(out, "==> Back up"); summary < 0 || question < summary || strings.Index(out, "I backed up this database") < question {
			t.Errorf("the wrong order:\n%s", out)
		}
		startedAgain(t, docker, imageID(installedBuild))
		if after := snapshot(t, filepath.Dir(dir)); after != before {
			t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
		}
	}

	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s := stateOf(t, dir); docker.index("manage migrate") < 0 || !s.Previous.AllData || !s.Previous.External {
		t.Errorf("Previous = %+v, commands = %q", s.Previous, docker.commands)
	}
}

// A crash during the migration must not leave flags that are too good.
func TestMigrationMarksBothBefore(t *testing.T) {
	for name, external := range map[string]bool{"container": false, "external": true} {
		t.Run(name, func(t *testing.T) {
			var dir string
			var docker *fakeDocker
			answers := []string{"2", "y"}
			if external {
				dir = existingExternal(t)
				docker = &fakeDocker{dir: dir}
				source(t, buildB)
				if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				setFlags(t, dir, false, false)
				answers = append(answers, "y")
			} else {
				dir, docker = updated(t)
			}
			source(t, format2)
			checked := false
			docker.hook = func(command string) {
				if !strings.Contains(command, "manage migrate") {
					return
				}
				checked = true
				s := stateOf(t, dir)
				for name, r := range map[string]*wizard.Recovery{"Attempt": s.Attempt, "Previous": s.Previous} {
					if r == nil || !r.AllData || r.External != external {
						t.Errorf("%s before the migration = %+v", name, r)
					}
				}
			}
			if out, err := runWizard(t, docker, nil, append([]string{dir}, answers...)...); err != nil || !checked {
				t.Fatalf("migrated %v, %v\n%s", checked, err, out)
			}
		})
	}
}

func TestUpdateOlderSource(t *testing.T) {
	dir, docker := existing(t)
	docker.runs = imageID(format2)
	docker.tags = map[string]string{"gostfix:local": docker.runs}
	docker.images = map[string]wizard.Build{docker.runs: format2}
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "This source is older")
	for _, not := range []string{"Update gostfix", "Change the settings", "Restore what"} {
		if strings.Contains(out, not) {
			t.Errorf("offers %q", not)
		}
	}
}

func TestUpdateOtherWizard(t *testing.T) {
	dir, _ := existing(t)
	other := t.TempDir()
	for _, name := range []string{"wizard", "internal", "docker"} {
		if err := os.CopyFS(filepath.Join(other, name), os.DirFS(filepath.Join("..", name))); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(other, "wizard", "render.go"), "package wizard\n")
	for _, target := range []string{dir, filepath.Join(t.TempDir(), "new")} {
		runner := &fakeRunner{}
		out, err := runWizard(t, runner, []string{"-source", other}, firstRun(target)...)
		if !errors.Is(err, wizard.ErrOtherWizard) || !strings.Contains(err.Error(), "go run ./gostfixwizard") {
			t.Errorf("err = %v", err)
		}
		if len(runner.commands) != 0 || strings.Contains(out, "domain") {
			t.Errorf("asked or did something before: %q\n%s", runner.commands, out)
		}
	}
}

func TestUpdateWithoutStartIsRefused(t *testing.T) {
	dirty := installedBuild
	dirty.Revision += "+"
	for name, tt := range map[string]struct {
		build   wizard.Build
		answers []string
	}{
		"update":              {buildB, []string{"2", "y"}},
		"change":              {buildB, []string{"3", "", "", "", "8443", "", "", "", "", "", "", "", "", "", "y"}},
		"uncommitted changes": {dirty, []string{"2", "y"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, tt.build)
			if err := os.Remove(filepath.Join(dir, "config", "master.cf")); err != nil { // something to restore
				t.Fatal(err)
			}
			parent := filepath.Dir(dir)
			before := snapshot(t, parent)
			docker.init()
			tags := docker.tags["gostfix:local"]
			out, err := runWizard(t, docker, []string{"-no-start"}, append([]string{dir}, tt.answers...)...)
			if err == nil || !strings.Contains(err.Error(), "-no-start") {
				t.Errorf("err = %v\n%s", err, out)
			}
			onlyRead(t, docker, parent, before)
			if docker.stopped || len(docker.tags) != 1 || docker.tags["gostfix:local"] != tags {
				t.Errorf("stopped %v, tags = %v", docker.stopped, docker.tags)
			}
		})
	}
}

// Without a stored way back no image is replaced.
func TestUpdateNeedsStoredRecovery(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") { // the state can't be replaced from now on
			state := filepath.Join(dir, "gostfixwizard.json")
			_ = os.Remove(state)
			_ = os.MkdirAll(filepath.Join(state, "x"), 0755)
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y", "n")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	if docker.tags["gostfix:local"] != imageID(installedBuild) || docker.index("--force-recreate") >= 0 {
		t.Errorf("tags = %v, commands = %q", docker.tags, docker.commands)
	}
	contains(t, err.Error(), firstBackup(t, dir))
}

// The run without start never sees the successful end, so it has no attempt.
func TestWithoutStartKeepsRecovery(t *testing.T) {
	port := []string{"2", "", "", "", "8443", "", "", "", "", "", "", "", "", "", "y"}
	// Access, port, mail address, port 587, external database, its address and credentials, mailboxes, delivery, user, password twice, certificate.
	database := []string{"2", "", "", "", "", "", "", "2", "db.example.net", "", "root", "db-secret", "", "", "", "", "", "", "new-password", "new-password", "", "y", "y"}
	// After a failed update restoring is offered too, before the settings.
	after := func(answers []string) []string { return append([]string{"3"}, answers[1:]...) }
	failed := func(t *testing.T) (string, *fakeDocker) { // buildB failed, so it is installed with a way back
		dir, docker := existing(t)
		source(t, buildB)
		docker.breaks(buildB)
		if out, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
			t.Fatalf("no error\n%s", out)
		}
		docker.broken = nil
		return dir, docker
	}
	for name, tt := range map[string]struct {
		prepare func(*testing.T) (string, *fakeDocker)
		answers []string
		allData bool
	}{
		"nothing to go back to":              {existing, port, false},
		"previous":                           {updated, port, false},
		"previous, another database":         {updated, database, true},
		"unfinished attempt":                 {failed, after(port), false},
		"unfinished attempt, other database": {failed, after(database), true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := tt.prepare(t)
			before := stateOf(t, dir)
			docker.commands = nil
			out, err := runWizard(t, docker, []string{"-no-start"}, append([]string{dir}, tt.answers...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			after := stateOf(t, dir)
			for name, r := range map[string][2]*wizard.Recovery{"Attempt": {before.Attempt, after.Attempt}, "Previous": {before.Previous, after.Previous}} {
				if (r[0] == nil) != (r[1] == nil) {
					t.Errorf("%s was %+v and is %+v", name, r[0], r[1])
				} else if r[0] != nil {
					want := *r[0]
					want.AllData = tt.allData
					if *r[1] != want {
						t.Errorf("%s = %+v, want %+v", name, *r[1], want)
					}
				}
			}
			built := installedBuild
			if before.Attempt != nil || before.Previous != nil {
				built = buildB
			}
			contains(t, out, "--label org.gostfix.revision="+built.Revision)
			if docker.index("docker tag") >= 0 || docker.index("docker build") >= 0 || !docker.stopped {
				t.Errorf("commands = %q", docker.commands)
			}
		})
	}
}

// setFlags changes what is stored about the recovery points.
func setFlags(t *testing.T, dir string, allData, external bool) {
	t.Helper()
	path := filepath.Join(dir, "gostfixwizard.json")
	var state map[string]any
	if err := json.Unmarshal([]byte(read(t, path)), &state); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, name := range []string{"attempt", "previous"} {
		if r, ok := state[name].(map[string]any); ok {
			r["allData"], r["external"] = allData, external
			found = true
		}
	}
	data, err := json.Marshal(state)
	if err != nil || !found {
		t.Fatalf("no recovery point: %v", err)
	}
	writeFile(t, path, string(data))
}

// updatedExternal has both recovery points: A was updated to B, C failed.
func updatedExternal(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	source(t, buildC)
	docker.breaks(buildC)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatalf("no error\n%s", out)
	}
	docker.broken, docker.commands = nil, nil
	if s := stateOf(t, dir); s.Attempt == nil || s.Previous == nil {
		t.Fatalf("state = %+v", s)
	}
	return dir, docker
}

// externalServer answers a change of the settings of an installation with an
// external database. The password of the default user is only asked for another
// database, the present one has the user already.
func externalServer(choice string, m wizard.MongoOptions, another bool, last ...string) []string {
	port := ""
	if m.Port != 0 {
		port = strconv.Itoa(m.Port)
	}
	// Domain, host, web access, port, mail address, port 587, database mode, its address and credentials, mailboxes, delivery, encryption.
	answers := []string{choice, "", "", "", "", "", "", "", m.Host, port, m.User, m.Password, "", "", ""}
	if another { // users exist, user, name, password twice
		answers = append(answers, "", "", "", "", "")
	} else {
		answers = append(answers, "", "")
	}
	answers = append(answers, "") // certificate
	if another && len(last) > 0 { // write the configuration, the database is backed up
		last = append([]string{last[0], "y"}, last[1:]...)
	}
	return append(answers, last...)
}

func externalHost(choice, host string, another bool, last ...string) []string {
	return externalServer(choice, wizard.MongoOptions{Host: host}, another, last...)
}

var goBackChoice = regexp.MustCompile(`(?m)^\s*(\d+)[.)] Go back to `)

// goBack chooses to go back, its number depends on the other choices.
func goBack(t *testing.T, docker *fakeDocker, dir string, answers ...string) (string, error) {
	t.Helper()
	commands := docker.commands
	out, err := runWizard(t, docker, nil, dir, "1")
	docker.commands = commands
	choice := goBackChoice.FindStringSubmatch(out)
	if err != nil || choice == nil {
		t.Fatalf("going back isn't offered: %v\n%s", err, out)
	}
	return runWizard(t, docker, nil, append([]string{dir, choice[1]}, answers...)...)
}

func TestWithoutStartMarksExternalDatabase(t *testing.T) {
	for name, tt := range map[string]struct {
		allData, external         bool // stored before
		host                      string
		wantAllData, wantExternal bool
	}{
		"same database":           {false, false, "db.example.net", false, true},
		"another database":        {false, false, "db2.example.net", true, false},
		"flags are never cleared": {true, true, "db.example.net", true, true},
		"nor by another one":      {true, true, "db2.example.net", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := updatedExternal(t)
			setFlags(t, dir, tt.allData, tt.external)
			if out, err := runWizard(t, docker, []string{"-no-start"}, append([]string{dir}, externalHost("3", tt.host, tt.host != "db.example.net", "y")...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			s := stateOf(t, dir)
			for name, r := range map[string]*wizard.Recovery{"Attempt": s.Attempt, "Previous": s.Previous} {
				if r == nil || r.AllData != tt.wantAllData || r.External != tt.wantExternal {
					t.Errorf("%s = %+v, want AllData %v, External %v", name, r, tt.wantAllData, tt.wantExternal)
				}
			}
		})
	}
}

// Before the backup is complete everything stays as it was.
func TestUpdateFailsBeforeCommit(t *testing.T) {
	for _, fail := range []string{"docker build", "docker stop", "/source"} {
		t.Run(fail, func(t *testing.T) {
			dir, docker := updated(t)
			source(t, buildC)
			state, config := read(t, dir, "gostfixwizard.json"), configuration(t, dir)
			docker.fail = fail
			out, err := runWizard(t, docker, nil, dir, "2", "y")
			if err == nil {
				t.Fatalf("no error\n%s", out)
			}
			if docker.stopped || docker.runs != imageID(buildB) || docker.tags["gostfix:local"] != imageID(buildB) || docker.tags["gostfix:previous"] != imageID(installedBuild) {
				t.Errorf("stopped %v, runs %s, tags = %v", docker.stopped, docker.runs, docker.tags)
			}
			if read(t, dir, "gostfixwizard.json") != state || len(backups(t, dir)) != 1 {
				t.Errorf("the state was changed, or a backup is left: %q", backups(t, dir))
			}
			sameConfiguration(t, config, configuration(t, dir))
			if fail == "docker build" && docker.index("docker stop") >= 0 {
				t.Error("the server was stopped for a failed build")
			}

			// The way back of the earlier update still works.
			docker.fail, docker.commands = "", nil
			if out, err := goBack(t, docker, dir, "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if docker.runs != imageID(installedBuild) {
				t.Errorf("runs %s", docker.runs)
			}
		})
	}
}

func TestUpdateFailsAndGoesBack(t *testing.T) {
	for name, tt := range map[string]struct {
		build wizard.Build
		fail  *regexp.Regexp
	}{
		"start":     {buildB, regexp.MustCompile(`--force-recreate`)},
		"tag":       {buildB, regexp.MustCompile(`^docker tag \S+ gostfix:local$`)},
		"migration": {format2, regexp.MustCompile(`manage migrate`)},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, tt.build)
			state, config := stateOf(t, dir), configuration(t, dir)
			failed := false
			docker.broken = func(command string) bool {
				if failed || !tt.fail.MatchString(command) {
					return false
				}
				failed = true
				writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "new data") // of the migration or a first mail
				return true
			}
			out, err := runWizard(t, docker, nil, dir, "2", "y", "y")
			if err == nil || !failed {
				t.Fatalf("the update failed, but: %v\n%s", err, out)
			}
			contains(t, out, "Go back to "+installedBuild.String()+"?")
			contains(t, err.Error(), installedBuild.String(), "runs again")
			if docker.stopped || docker.runs != imageID(installedBuild) || docker.tags["gostfix:local"] != imageID(installedBuild) {
				t.Errorf("stopped %v, runs %s, tags = %v", docker.stopped, docker.runs, docker.tags)
			}
			sameConfiguration(t, config, configuration(t, dir))
			if s := stateOf(t, dir); s.Attempt != nil || s.Previous != nil || *s.Installed != *state.Installed {
				t.Errorf("state = %+v", s)
			}
			want, copies := "new data", 1 // compatible data stays
			if tt.build == format2 {
				want, copies = "users", 2 // the converted data is in the second directory
			}
			if got := read(t, dir, "db", "WiredTiger"); got != want || len(backups(t, dir)) != copies {
				t.Errorf("database = %q, want %q, backups = %q", got, want, backups(t, dir))
			}
		})
	}
}

func TestUpdateFailedWriteGoesBack(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	config := configuration(t, dir)
	defer func(original func(string, []wizard.File) error) { writeFiles = original }(writeFiles)
	writeFiles = func(dir string, _ []wizard.File) error {
		writeFile(t, filepath.Join(dir, "config", "main.cf"), "half")
		return errors.New("disk full")
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y", "y")
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("%v\n%s", err, out)
	}
	sameConfiguration(t, config, configuration(t, dir))
	if docker.stopped || docker.runs != imageID(installedBuild) {
		t.Errorf("stopped %v, runs %s", docker.stopped, docker.runs)
	}
}

// A failed start may leave containers that write.
func TestGoBackStopsFirst(t *testing.T) {
	dir, docker := existing(t)
	source(t, format2)
	docker.breaks(format2)
	docker.hook = func(command string) {
		if (strings.Contains(command, "/source") || strings.HasPrefix(command, "docker tag")) && !docker.stopped {
			t.Errorf("containers run during %q", command)
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y", "y")
	if err == nil || docker.runs != imageID(installedBuild) {
		t.Fatalf("%v, runs %s\n%s", err, docker.runs, out)
	}

	dir, docker = existing(t)
	docker.breaks(format2)
	stops := 0
	docker.hook = func(command string) {
		if strings.HasPrefix(command, "docker stop") {
			stops++
			docker.noStop = stops > 1
		}
	}
	out, err = runWizard(t, docker, nil, dir, "2", "y", "y")
	if err == nil || len(backups(t, dir)) != 1 || docker.tags["gostfix:local"] != imageID(format2) {
		t.Errorf("went back although containers run: %v, %q, %v\n%s", err, backups(t, dir), docker.tags, out)
	}
}

func TestUpdateFailsAndGoesBackLater(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.breaks(buildB)
	out, err := runWizard(t, docker, nil, dir, "2", "y", "n")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "may not run", "go back", firstBackup(t, dir))
	first := stateOf(t, dir).Attempt
	if first == nil || first.ImageID != imageID(installedBuild) {
		t.Fatalf("Attempt = %+v", first)
	}

	// The next attempt fails too: B never worked, the way back is still A.
	source(t, buildC)
	docker.breaks(buildC)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatalf("no error\n%s", out)
	}
	if s := stateOf(t, dir); s.Attempt == nil || *s.Attempt != *first || docker.tags["gostfix:attempt"] != first.ImageID {
		t.Errorf("Attempt = %+v, want %+v, tags = %v", s.Attempt, first, docker.tags)
	}

	docker.broken = nil
	out, err = goBack(t, docker, dir, "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "Go back to "+installedBuild.String())
	if s := stateOf(t, dir); docker.runs != imageID(installedBuild) || s.Attempt != nil || s.Previous != nil {
		t.Errorf("runs %s, state = %+v", docker.runs, s)
	}
}

func TestUpdateSucceedsAfterFailure(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.breaks(buildB)
	if _, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatal("no error")
	}
	docker.broken = nil
	source(t, buildC)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s := stateOf(t, dir)
	if s.Attempt != nil || s.Previous == nil || s.Previous.ImageID != imageID(installedBuild) || docker.tags["gostfix:previous"] != imageID(installedBuild) || docker.tags["gostfix:attempt"] != "" {
		t.Errorf("state = %+v, Previous = %+v, tags = %v", s, s.Previous, docker.tags)
	}
}

func TestUpdateAborted(t *testing.T) {
	for _, during := range []string{"docker build", "--force-recreate"} {
		dir, docker := existing(t)
		source(t, buildB)
		ctx, cancel := context.WithCancel(context.Background())
		docker.broken = func(command string) bool {
			if strings.Contains(command, during) {
				cancel()
				return true
			}
			return false
		}
		var out strings.Builder
		in := strings.NewReader(strings.Join([]string{dir, "2", "y", "y"}, "\n") + "\n")
		if err := run(ctx, []string{"-accessible", "-source", ".."}, in, &out, docker); !errors.Is(err, wizard.ErrAborted) {
			t.Errorf("%s: %v", during, err)
		}
		cancel()
		if during == "docker build" {
			if docker.stopped || docker.tags["gostfix:local"] != imageID(installedBuild) || len(backups(t, dir)) != 0 {
				t.Errorf("changed: %v, %q", docker.tags, backups(t, dir))
			}
			continue
		}
		contains(t, out.String(), "may not run", "go back")
		if strings.Contains(out.String(), "Go back to "+installedBuild.String()+"?") {
			t.Error("asked after Ctrl+C")
		}
		if s := stateOf(t, dir); s.Attempt == nil {
			t.Error("the way back is lost")
		}
	}
}

func TestGoBackKeepsNewMail(t *testing.T) {
	dir, docker := updated(t)
	writeFile(t, filepath.Join(dir, "mail", "bob"), "new mail")
	writeFile(t, filepath.Join(dir, "config", "main.cf"), "of the new version")
	writeFile(t, filepath.Join(dir, "config", "main.cf.new"), "x")
	previous := *stateOf(t, dir).Previous
	want := configuration(t, previous.Backup)
	out, err := goBack(t, docker, dir, "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if read(t, dir, "mail", "bob") != "new mail" {
		t.Error("new mail is lost")
	}
	sameConfiguration(t, want, configuration(t, dir))
	inOrder(t, docker, "docker stop", "/source", "docker tag", "--force-recreate")
	if docker.index("docker build") >= 0 {
		t.Error("the old version was built again")
	}
	s := stateOf(t, dir)
	if docker.runs != imageID(installedBuild) || s.Previous != nil || *s.Installed != installedBuild {
		t.Errorf("runs %s, state = %+v", docker.runs, s)
	}
	names := backups(t, dir)
	if len(names) != 2 || read(t, previous.Backup, "mail", "alice") != "mail" {
		t.Errorf("backups = %q", names)
	}
}

func TestGoBackWithAllData(t *testing.T) {
	dir, docker := existing(t)
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeFile(t, filepath.Join(dir, "mail", "bob"), "new mail")
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "format 2")
	backup := stateOf(t, dir).Previous.Backup

	parent := filepath.Dir(dir)
	before := snapshot(t, parent)
	docker.commands = nil
	out, err := goBack(t, docker, dir, "n")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("%v\n%s", err, out)
	}
	contains(t, out, "mail and changes since")
	onlyRead(t, docker, parent, before)

	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if read(t, dir, "db", "WiredTiger") != "users" || read(t, backup, "db", "WiredTiger") != "users" {
		t.Error("the database of the backup isn't back, or the backup is gone")
	}
	if _, err := os.Stat(filepath.Join(dir, "mail", "bob")); err == nil {
		t.Error("mail without its database entry is left")
	}
	names := slices.DeleteFunc(backups(t, dir), func(name string) bool { return name == backup })
	if len(names) != 1 || read(t, names[0], "mail", "bob") != "new mail" {
		t.Errorf("the new mail isn't in the renamed directory: %q", names)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Errorf("mode of the data directory: %v, %v", info, err)
	}
	if docker.runs != imageID(installedBuild) {
		t.Errorf("runs %s", docker.runs)
	}
}

func TestGoBackExternalDatabase(t *testing.T) {
	prepare := func(t *testing.T) (string, *fakeDocker) {
		dir := existingExternal(t)
		docker := &fakeDocker{dir: dir}
		source(t, format2)
		if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		docker.commands = nil
		return dir, docker
	}

	dir, docker := prepare(t)
	goBackWithoutDatabase(t, docker, dir)
	docker.commands = nil
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker stop", "docker tag "+imageID(installedBuild)+" gostfix:local", "manage check-format", "--force-recreate")

	dir, docker = prepare(t)
	docker.fail = "check-format"
	docker.runs = imageID(format2)
	backup := stateOf(t, dir).Previous.Backup
	out, err := goBack(t, docker, dir, "y", "y")
	if err == nil || !docker.stopped || docker.index("--force-recreate") >= 0 {
		t.Fatalf("started with a database of another format: %v, %q\n%s", err, docker.commands, out)
	}
	names := backups(t, dir)
	if len(names) != 2 || !slices.Contains(names, backup) {
		t.Errorf("backups = %q", names)
	}
	contains(t, err.Error(), append(names, "The database is restored already", "go back again")...)
}

// The old image may be from before the command existed.
func TestGoBackChecksFormatWithTheNewImage(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	docker.init()
	docker.images[docker.runs] = wizard.Build{} // no labels
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	docker.commands = nil
	docker.hook = func(command string) {
		if strings.Contains(command, "check-format") && (docker.tags["gostfix:local"] != imageID(format2) || !strings.Contains(command, "-expect 1")) {
			t.Errorf("%q runs in %s", command, docker.tags["gostfix:local"])
		}
	}
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "check-format", "docker tag "+imageID(installedBuild)+" gostfix:local", "--force-recreate")
}

// Failed B→C, back to B, then back to A.
func TestGoBackTwice(t *testing.T) {
	dir, docker := updated(t)
	source(t, buildC)
	docker.breaks(buildC)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err == nil || docker.runs != imageID(buildB) {
		t.Fatalf("%v, runs %s\n%s", err, docker.runs, out)
	}
	if s := stateOf(t, dir); s.Previous == nil || s.Previous.ImageID != imageID(installedBuild) || docker.tags["gostfix:previous"] != imageID(installedBuild) {
		t.Fatalf("Previous = %+v, tags = %v", s.Previous, docker.tags)
	}
	docker.broken = nil
	if out, err := goBack(t, docker, dir, "y"); err != nil || docker.runs != imageID(installedBuild) {
		t.Errorf("%v, runs %s\n%s", err, docker.runs, out)
	}
}

// A new installation has nothing to go back to: the old one is in the backup.
func TestCleanForgetsRecovery(t *testing.T) {
	dir, docker := updated(t)
	out, err := runWizard(t, docker, nil, append([]string{dir, "4"}, firstRun(dir)[1:]...)...) // keep, change, go back, clean
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s := stateOf(t, dir); s.Attempt != nil || s.Previous != nil || s.Installed == nil || *s.Installed != buildB {
		t.Errorf("state = %+v", s)
	}
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "new")
	if out, err := runWizard(t, docker, nil, dir, "1"); err != nil || strings.Contains(out, "Go back to") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestGoBackOnlyOneVersion(t *testing.T) {
	dir, docker := updated(t)
	source(t, buildC)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil || docker.runs != imageID(buildB) {
		t.Fatalf("%v, runs %s\n%s", err, docker.runs, out)
	}
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil || strings.Contains(out, "Go back to") {
		t.Errorf("%v\n%s", err, out)
	}
}

// A and C use the external database E1, B another one: what C wrote to E1 is
// unknown to the backup of A.
func TestGoBackRemembersUsedDatabase(t *testing.T) {
	toHost := func(host string, last ...string) []string { return externalHost("3", host, true, last...) }
	dir := existingExternal(t)
	config := configuration(t, dir)
	docker := &fakeDocker{dir: dir}
	step := func(b wizard.Build, fails bool, answers []string) {
		t.Helper()
		source(t, b)
		docker.broken = nil
		if fails {
			docker.breaks(b)
		}
		out, err := runWizard(t, docker, nil, append([]string{dir}, answers...)...)
		if (err != nil) != fails {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	step(buildB, false, toHost("db2.example.net", "y"))
	if p := stateOf(t, dir).Previous; p == nil || !p.AllData || p.External {
		t.Fatalf("after A(E1) to B(E2): %+v", p)
	}
	step(buildC, true, toHost("db.example.net", "y", "y"))
	if docker.runs != imageID(buildB) {
		t.Fatalf("runs %s", docker.runs)
	}
	if p := stateOf(t, dir).Previous; p == nil || !p.External {
		t.Errorf("after the failed C(E1) and going back to B: %+v", p)
	}
	docker.broken = nil
	goBackNeedsDatabase(t, dir, docker, config)
}

// A and B use the external database E1 with the same format, then B gets
// another one: the mail that B received is in E1, but not in the backup of A.
func TestGoBackAfterUsedDatabaseWasReplaced(t *testing.T) {
	dir := existingExternal(t)
	config := configuration(t, dir)
	docker := &fakeDocker{dir: dir}
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := stateOf(t, dir).Previous; p == nil || p.AllData || !p.External {
		t.Fatalf("after A(E1) to B(E1): %+v", p)
	}
	writeFile(t, filepath.Join(dir, "mail", "bob"), "indexed in E1")
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("2", "db2.example.net", true, "y")...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	goBackNeedsDatabase(t, dir, docker, config)
	if _, err := os.Stat(filepath.Join(dir, "mail", "bob")); err == nil {
		t.Error("mail without its entry in the restored database is left")
	}
}

// goBackNeedsDatabase goes back to installedBuild with config and the external
// database db.example.net, which was used since the backup.
func goBackNeedsDatabase(t *testing.T, dir string, docker *fakeDocker, config map[string]string) {
	t.Helper()
	goBackWithoutDatabase(t, docker, dir)
	docker.commands = nil
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker stop", "check-format", "--force-recreate")
	if docker.runs != imageID(installedBuild) {
		t.Errorf("runs %s", docker.runs)
	}
	sameConfiguration(t, config, configuration(t, dir))
}

func TestUpdateWithoutImage(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.init()
	docker.tags, docker.images, docker.runs = map[string]string{}, map[string]wizard.Build{}, ""
	docker.breaks(buildB)
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, out, "can't go back", installedBuild.String()) // known from the state
	if strings.Contains(out, "Go back to") {
		t.Errorf("offers what is impossible:\n%s", out)
	}
	contains(t, err.Error(), firstBackup(t, dir))

	// The image is buildB already, so there is nothing to update, but to restore: change the settings, to the same ones.
	docker.broken = nil
	if out, err := runWizard(t, docker, nil, dir, "3", "", "", "", "", "", "", "", "", "", "", "", "", "", "y"); err != nil || docker.runs != imageID(buildB) {
		t.Errorf("%v, runs %s\n%s", err, docker.runs, out)
	}
	if s := stateOf(t, dir); s.Attempt != nil || s.Previous != nil {
		t.Errorf("state = %+v", s)
	}
}

func migrated(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir, docker := existing(t)
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := stateOf(t, dir).Previous; p == nil || !p.AllData {
		t.Fatalf("Previous = %+v", p)
	}
	return dir, docker
}

// The image stays, so it's about the settings: address, secrets, certificate.
func TestFailedChangeGoesBackToTheSettings(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T) (string, *fakeDocker){
		"first": existing, "after an update": updated, "after a migration": migrated,
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := prepare(t)
			previous := stateOf(t, dir).Previous
			docker.init()
			config, runs, tag := configuration(t, dir), docker.runs, docker.tags["gostfix:previous"]
			failed := false
			docker.broken = func(command string) bool {
				if failed || !strings.Contains(command, "--force-recreate") {
					return false
				}
				failed = true
				writeFile(t, filepath.Join(dir, "mail", "bob"), "new mail")
				writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "with new mail")
				return true
			}
			out, err := runWizard(t, docker, nil, dir, "2", "", "mx.example.com", "", "8443", "", "", "", "", "", "", "", "", "", "y", "y")
			if err == nil || !failed {
				t.Fatalf("%v\n%s", err, out)
			}
			contains(t, out, "Go back to the settings before?")
			sameConfiguration(t, config, configuration(t, dir))
			s := stateOf(t, dir)
			if s.WebPort != 443 || s.Attempt != nil || docker.runs != runs || docker.stopped || docker.tags["gostfix:previous"] != tag {
				t.Errorf("state = %+v, runs %s, stopped %v", s, docker.runs, docker.stopped)
			}
			if read(t, dir, "mail", "bob") != "new mail" || read(t, dir, "db", "WiredTiger") != "with new mail" {
				t.Error("new mail is lost")
			}
			if (previous == nil) != (s.Previous == nil) || previous != nil && *previous != *s.Previous {
				t.Errorf("Previous = %+v, want %+v", s.Previous, previous)
			}
		})
	}
}

// Mail files and database belong together, so everything goes back.
func TestFailedChangeOfTheDatabaseGoesBack(t *testing.T) {
	dir, docker := existing(t)
	config := configuration(t, dir)
	failed := false
	docker.broken = func(command string) bool {
		if failed || !strings.Contains(command, "--force-recreate") {
			return false
		}
		failed = true
		writeFile(t, filepath.Join(dir, "mail", "bob"), "indexed in the other database")
		return true
	}
	// Domain, host, port, external, its host, port, user, password, mailboxes, delivery, user, name, password twice, certificate.
	out, err := runWizard(t, docker, nil, dir, "2", "", "", "", "", "", "", "2", "db.example.net", "", "root", "db-secret", "", "", "", "", "", "", "new-password", "new-password", "", "y", "y", "y")
	if err == nil || !failed {
		t.Fatalf("%v\n%s", err, out)
	}
	sameConfiguration(t, config, configuration(t, dir))
	if _, err := os.Stat(filepath.Join(dir, "mail", "bob")); err == nil {
		t.Error("mail of the other database is left")
	}
	if read(t, dir, "db", "WiredTiger") != "users" || docker.index("check-format") >= 0 {
		t.Errorf("commands = %q", docker.commands)
	}
}

// existingCredentials has an external database with a user and a password.
func existingCredentials(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	answers := slices.Clone(externalMongo)
	answers[9], answers[10] = "gostfix", "old-secret"
	firstInstallation(t, append(append([]string{dir}, answers...), "y", "y")...)
	writeFile(t, filepath.Join(dir, "mail", "alice"), "mail")
	return dir, &fakeDocker{dir: dir}
}

func mongoOf(t *testing.T, dir string) wizard.MongoOptions {
	t.Helper()
	o, err := wizard.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	return o.Mongo
}

// The old server has to get its old address and credentials before it starts.
func TestFailedChangeOfExternalDatabaseGoesBack(t *testing.T) {
	another := wizard.MongoOptions{Mode: wizard.MongoExternal, Host: "db2.example.net", Port: 27018, User: "other", Password: "new-secret"}
	credentials := wizard.MongoOptions{Mode: wizard.MongoExternal, Host: "db.example.net", Port: 27017, User: "other", Password: "new-secret"}
	for name, tt := range map[string]struct {
		answers  []string
		want     wizard.MongoOptions // while the change is tried
		password string              // file
		keepMail bool                // the same database, so new mail stays
	}{
		"address and credentials": {externalServer("2", another, true, "y", "y"), another, "external-dbpassword", false},
		"credentials":             {externalServer("2", credentials, false, "y", "y"), credentials, "external-dbpassword", true},
		// Domain, host, web access, port, mail address, port 587, container, root password, mailboxes, delivery, user, name, password twice, certificate.
		"container": {[]string{"2", "", "", "", "", "", "", "1", "new-secret", "", "", "", "", "", "", "", "", "y", "y"},
			wizard.MongoOptions{Mode: wizard.MongoContainer}, "container-dbpassword", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existingCredentials(t)
			config, mongo := configuration(t, dir), mongoOf(t, dir)
			if mongo.User != "gostfix" || mongo.Password != "old-secret" {
				t.Fatalf("installed with %+v", mongo)
			}
			starts := 0
			docker.broken = func(command string) bool {
				if !strings.Contains(command, "--force-recreate") {
					return false
				}
				starts++
				if starts > 1 {
					sameConfiguration(t, config, configuration(t, dir))
					return false
				}
				got := mongoOf(t, dir)
				if got.Mode != tt.want.Mode || got.Mode == wizard.MongoExternal && got != tt.want {
					t.Errorf("tried with %+v, want %+v", got, tt.want)
				}
				if password := read(t, dir, "secrets", tt.password); password != "new-secret" {
					t.Errorf("tried with the password %q", password)
				}
				writeFile(t, filepath.Join(dir, "mail", "bob"), "new mail")
				writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "of the container")
				return true
			}
			out, err := runWizard(t, docker, nil, append([]string{dir}, tt.answers...)...)
			if err == nil || starts != 2 || docker.stopped {
				t.Fatalf("%d starts, stopped %v, %v\n%s", starts, docker.stopped, err, out)
			}
			sameConfiguration(t, config, configuration(t, dir))
			if got := mongoOf(t, dir); got != mongo {
				t.Errorf("state = %+v, want %+v", got, mongo)
			}
			if s := stateOf(t, dir); s.Attempt != nil {
				t.Errorf("Attempt = %+v", s.Attempt)
			}
			if read(t, dir, "mail", "alice") != "mail" {
				t.Error("old mail is lost")
			}
			if _, err := os.Stat(filepath.Join(dir, "mail", "bob")); (err == nil) != tt.keepMail {
				t.Errorf("new mail: %v, want it to stay: %v", err, tt.keepMail)
			}
			if _, err := os.Stat(filepath.Join(dir, "db", "WiredTiger")); !tt.keepMail && err == nil {
				t.Error("the database of the container is left")
			}
		})
	}
}

// The format is checked in the database of the old configuration.
func TestGoBackChecksFormatWithOldCredentials(t *testing.T) {
	dir, docker := existingCredentials(t)
	config, mongo := configuration(t, dir), mongoOf(t, dir)
	source(t, format2)
	changed := wizard.MongoOptions{Host: "db.example.net", User: "other", Password: "new-secret"}
	// The external database is backed up, write the configuration.
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalServer("3", changed, false, "y", "y")...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := mongoOf(t, dir); got.User != "other" || got.Password != "new-secret" {
		t.Fatalf("updated with %+v", got)
	}
	docker.commands = nil
	docker.hook = func(command string) {
		if strings.Contains(command, "check-format") || strings.Contains(command, "--force-recreate") {
			sameConfiguration(t, config, configuration(t, dir))
		}
	}
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker stop", "check-format", "--force-recreate")
	if got := mongoOf(t, dir); got != mongo {
		t.Errorf("state = %+v, want %+v", got, mongo)
	}
}

func TestUpdateKeepsHandChanges(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	path := filepath.Join(dir, "config", "main.cf")
	mine := read(t, path) + "# mine\n"
	writeFile(t, path, mine)
	// As if the installed version had rendered something else.
	state := filepath.Join(dir, "gostfixwizard.json")
	changed := regexp.MustCompile(`("config/main.cf": )"[0-9a-f]+"`).ReplaceAllString(read(t, state), `$1"00"`)
	writeFile(t, state, changed)
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if read(t, path) != mine || strings.Contains(read(t, path+".new"), "# mine") {
		t.Error("the change is lost, or the new version isn't there")
	}
	if strings.Count(out, "main.cf.new") < 2 {
		t.Errorf("not told before and after:\n%s", out)
	}
	if !strings.Contains(read(t, state), `"config/main.cf": "00"`) {
		t.Error("the hash of a file that wasn't written was replaced")
	}
}

// Whatever fails on the way back, the next run can repeat it.
func TestGoBackCanBeRepeated(t *testing.T) {
	// The names are part of the paths in the commands, so they can't be the commands.
	fails := map[string]string{
		"check": "check-format",
		"tag":   "docker tag " + imageID(installedBuild) + " gostfix:local",
		"start": "--force-recreate",
	}
	for _, name := range []string{"check", "tag", "start", "check legacy", "tag legacy", "start legacy"} {
		t.Run(name, func(t *testing.T) {
			step, _, legacy := strings.Cut(name, " ")
			fail := fails[step]
			dir := existingExternal(t)
			docker := &fakeDocker{dir: dir}
			docker.init()
			if legacy {
				docker.images[docker.runs] = wizard.Build{} // no labels, and no check-format
				docker.broken = func(command string) bool {
					return strings.Contains(command, "check-format") && docker.images[docker.tags["gostfix:local"]].Format == 0
				}
			}
			source(t, format2)
			if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			previous := *stateOf(t, dir).Previous
			docker.fail = fail
			if out, err := goBack(t, docker, dir, "y", "y"); err == nil {
				t.Fatalf("no error\n%s", out)
			}
			if s := stateOf(t, dir); s.Attempt == nil || *s.Attempt != previous {
				t.Fatalf("Attempt = %+v, want %+v", s.Attempt, previous)
			}
			docker.fail = ""
			if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if s := stateOf(t, dir); docker.runs != imageID(installedBuild) || s.Attempt != nil || s.Previous != nil {
				t.Errorf("runs %s, state = %+v", docker.runs, s)
			}
			if len(docker.tags) != 1 {
				t.Errorf("tags are left: %v", docker.tags)
			}
		})
	}
}

// Until the restored data is complete, with a state that knows the way back, the
// present data stays in its place.
func TestGoBackWithAllDataFailsBefore(t *testing.T) {
	for _, name := range []string{"copy", "state", "copy after failed update"} {
		t.Run(name, func(t *testing.T) {
			step, _, unfinished := strings.Cut(name, " ")
			dir, docker := existing(t)
			source(t, format2)
			if unfinished { // the containers run, but too late for the update
				docker.breaks(format2)
				if out, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
					t.Fatalf("no error\n%s", out)
				}
				docker.broken = nil
			} else if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			writeFile(t, filepath.Join(dir, "mail", "bob"), "new mail")
			before, count := stateOf(t, dir), len(backups(t, dir))
			if step == "copy" {
				docker.fail = "/source"
			} else { // the state can't be written into the copy
				path := filepath.Join(before.Previous.Backup, "gostfixwizard.json")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(path, "x"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			out, err := goBack(t, docker, dir, "y")
			if err == nil {
				t.Fatalf("no error\n%s", out)
			}
			contains(t, err.Error(), "nothing was changed")
			if step == "copy" && len(backups(t, dir)) != count {
				t.Errorf("backups = %q", backups(t, dir))
			}
			if read(t, dir, "mail", "bob") != "new mail" || !reflect.DeepEqual(stateOf(t, dir), before) {
				t.Errorf("the present data was changed: %+v", stateOf(t, dir))
			}
			if docker.stopped || docker.runs != imageID(format2) {
				t.Errorf("the present version doesn't run again: stopped %v, runs %s", docker.stopped, docker.runs)
			}
		})
	}
}

// A on E1, B on E2, C on E1: in the backup of B the way back to A still counts
// as safe. It may not come back with it.
func TestGoBackDoesNotReviveOldRecovery(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("3", "db2.example.net", true, "y")...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	source(t, buildC)
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("3", "db.example.net", true, "y")...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	previous := *stateOf(t, dir).Previous
	if s := stateOf(t, previous.Backup); s.Previous == nil || !previous.AllData {
		t.Fatalf("the backup has no way back: %+v, %+v", s, previous)
	}
	checked := false
	docker.hook = func(command string) { // the first command after the data was replaced
		if s := stateOf(t, dir); !checked && s.Installed != nil && *s.Installed == buildB {
			checked = true
			if s.Previous != nil || s.Attempt == nil || *s.Attempt != previous {
				t.Errorf("state during %q: Attempt = %+v, Previous = %+v", command, s.Attempt, s.Previous)
			}
		}
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil || !checked {
		t.Fatalf("%v, checked %v\n%s", err, checked, out)
	}
	if s := stateOf(t, dir); s.Attempt != nil || s.Previous != nil || docker.runs != imageID(buildB) {
		t.Errorf("runs %s, state = %+v", docker.runs, s)
	}
}

// The wizard was interrupted after it saved the attempt and before the tag.
func TestAttemptGetsItsTagLater(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.breaks(buildB)
	if _, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatal("no error")
	}
	delete(docker.tags, "gostfix:attempt")
	source(t, buildC)
	docker.breaks(buildC)
	if _, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatal("no error")
	}
	if got := docker.tags["gostfix:attempt"]; got != imageID(installedBuild) {
		t.Errorf("gostfix:attempt = %q", got)
	}
}

// A→B worked, but the image of A didn't get its tag.
func TestPreviousGetsItsTagLater(t *testing.T) {
	dir, docker := existing(t)
	source(t, buildB)
	docker.fail = "gostfix:previous"
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.tags["gostfix:attempt"] != imageID(installedBuild) {
		t.Fatalf("the image isn't protected: %v", docker.tags)
	}
	docker.fail = ""
	source(t, buildC)
	docker.breaks(buildC)
	if _, err := runWizard(t, docker, nil, dir, "2", "y", "n"); err == nil {
		t.Fatal("no error")
	}
	if docker.tags["gostfix:previous"] != imageID(installedBuild) || docker.tags["gostfix:attempt"] != imageID(buildB) {
		t.Errorf("tags = %v", docker.tags)
	}
}

// The wizard was killed while the data directory had another name.
func TestInterruptedSwapIsFound(t *testing.T) {
	for _, name := range []string{"path", "link", "link to a link"} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			source(t, format2)
			if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			answer := dir
			if name != "path" {
				answer = filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(dir, answer); err != nil {
					t.Fatal(err)
				}
			}
			if name == "link to a link" {
				if err := os.Symlink("link", answer+"2"); err != nil {
					t.Fatal(err)
				}
				answer += "2"
			}
			present := wizard.FreeBackupDir(dir, time.Now().Add(time.Hour))
			if err := os.CopyFS(present+"-swap", os.DirFS(stateOf(t, dir).Previous.Backup)); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dir, present); err != nil {
				t.Fatal(err)
			}
			out, err := goBack(t, docker, answer, "y") // finds it with its way back
			if err != nil || docker.runs != imageID(installedBuild) {
				t.Fatalf("%v, runs %s\n%s", err, docker.runs, out)
			}
			if read(t, dir, "mail", "alice") != "mail" {
				t.Error("the mail is gone")
			}
		})
	}
}

func TestMountPointGoesBackByHand(t *testing.T) {
	mountPoint = func(string) bool { return true }
	t.Cleanup(func() { mountPoint = wizard.MountPoint })

	dir, docker := existing(t)
	source(t, format2)
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "is a mount point", "by hand")
	backup := stateOf(t, dir).Previous.Backup
	parent := filepath.Dir(dir)
	before := snapshot(t, parent)
	docker.commands = nil
	out, err = goBack(t, docker, dir)
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "mount point", backup, "docker tag "+imageID(installedBuild)+" gostfix:local", "Nothing was changed")
	onlyRead(t, docker, parent, before)

	// After a failed update there is no question that can't be fulfilled.
	dir, docker = existing(t)
	docker.breaks(format2)
	out, err = runWizard(t, docker, nil, dir, "2", "y", "y")
	if err == nil || strings.Contains(out, "Go back to") {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, err.Error(), "mount point", firstBackup(t, dir))

	// The configuration alone can go back.
	dir, docker = existing(t)
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil || docker.runs != imageID(installedBuild) {
		t.Errorf("%v, runs %s\n%s", err, docker.runs, out)
	}
}
