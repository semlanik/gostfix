package wizard

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var (
	oldBuild = Build{Version: "0.1.0", Revision: "aaaaaaaaaaaa", Format: 1}
	newBuild = Build{Version: "0.2.0", Revision: "bbbbbbbbbbbb", Format: 1}
)

func TestStepsMigrate(t *testing.T) {
	for name, change := range map[string]func(*Options){"container": nil, "external": external} {
		o := testOptions(t)
		if change != nil {
			change(&o)
		}
		without := Steps(o)
		o.Migrate = true
		steps := Steps(o)
		index := slices.IndexFunc(steps, func(s Step) bool { return slices.Contains(s.Args, "migrate") })
		if index < 0 {
			t.Fatalf("%s: no migration: %+v", name, steps)
		}
		if want := []string{"run", "--rm", "-T", "gostfix", "manage", "migrate"}; !slices.Equal(steps[index].Args, want) {
			t.Errorf("%s: step = %+v, want %q", name, steps[index], want)
		}
		for i, step := range steps {
			if slices.Contains(step.Args, "manage") && i < index {
				t.Errorf("%s: %q uses the data before the migration", name, step.Args)
			}
			if step.Title == "Start MongoDB" && i > index {
				t.Errorf("%s: the migration needs the database", name)
			}
		}
		if rest := slices.Delete(slices.Clone(steps), index, index+1); !reflect.DeepEqual(rest, without) {
			t.Errorf("%s: other steps changed: %+v", name, rest)
		}
	}
}

func TestBuildImageTagAndLabels(t *testing.T) {
	o := testOptions(t)
	r := &recordingRunner{}
	if err := BuildImage(context.Background(), r, o, "gostfix:new", oldBuild, io.Discard); err != nil {
		t.Fatal(err)
	}
	line := strings.Join(r.lines, "\n")
	for _, want := range []string{"docker build ", "-t gostfix:new", "--label org.gostfix.version=0.1.0", "--label org.gostfix.revision=aaaaaaaaaaaa", "--label org.gostfix.format=1"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q misses %q", line, want)
		}
	}
	if strings.Contains(line, "gostfix:local") {
		t.Errorf("the installed image is replaced: %q", line)
	}

	r = &recordingRunner{}
	if err := BuildImage(context.Background(), r, o, "gostfix:new", Build{}, io.Discard); err != nil || strings.Contains(strings.Join(r.lines, ""), "--label") {
		t.Errorf("labels of an unknown build: %q, %v", r.lines, err)
	}

	o.Installed = &newBuild
	if commands := ManualCommands(nil, o); !strings.Contains(commands[0], "-t gostfix:local") || !strings.Contains(commands[0], "org.gostfix.revision=bbbbbbbbbbbb") {
		t.Errorf("manual build = %q", commands[0])
	}
}

func TestVersions(t *testing.T) {
	dirty := oldBuild
	dirty.Revision += "+"
	format2 := Build{Version: "0.2.0", Revision: "bbbbbbbbbbbb", Format: 2}
	for _, tt := range []struct {
		name            string
		inst, source    Build
		same, sourceOld bool
	}{
		{"same", oldBuild, oldBuild, true, false},
		{"other revision", oldBuild, Build{Version: "0.1.0", Revision: "bbbbbbbbbbbb", Format: 1}, false, false},
		{"uncommitted changes", dirty, dirty, false, false},
		{"unknown", Build{}, Build{}, false, false},
		{"without labels", Build{}, oldBuild, false, false},
		{"newer format", oldBuild, format2, false, false},
		{"older format", format2, oldBuild, false, true},
		{"unknown source format counts as 1", format2, Build{}, false, true},
	} {
		v := Versions{Checked: true, Installed: tt.inst, Source: tt.source}
		if v.Same() != tt.same || v.Older() != tt.sourceOld {
			t.Errorf("%s: Same() = %v, Older() = %v", tt.name, v.Same(), v.Older())
		}
	}
}

func TestActionsWithVersions(t *testing.T) {
	same := Versions{Checked: true, Installed: oldBuild, Source: oldBuild}
	other := Versions{Checked: true, Installed: oldBuild, Source: newBuild}
	unknown := Versions{Checked: true, Source: newBuild}
	older := Versions{Checked: true, Installed: Build{Version: "0.3.0", Revision: "cccccccccccc", Format: 2}, Source: newBuild}
	back := func(v Versions) Versions { v.Back = &Recovery{Build: oldBuild}; return v }
	problems := []Problem{{"queue", "missing"}}
	const keep, restore, change, clean, update, goBack = ActionKeep, ActionRestore, ActionChange, ActionClean, ActionUpdate, ActionGoBack
	for _, tt := range []struct {
		name string
		i    Inspection
		want []Action
	}{
		{"same", Inspection{StateOK: true, Versions: same}, []Action{keep, change, clean}},
		{"same, broken", Inspection{StateOK: true, Versions: back(same), Problems: problems}, []Action{keep, restore, change, goBack, clean}},
		{"other", Inspection{StateOK: true, Versions: other}, []Action{keep, update, change, clean}},
		{"other, broken", Inspection{StateOK: true, Versions: other, Problems: problems}, []Action{keep, update, change, clean}},
		{"unknown", Inspection{StateOK: true, Versions: back(unknown)}, []Action{keep, update, change, goBack, clean}},
		{"other, answers lost", Inspection{Versions: other, Problems: problems}, []Action{keep, update, clean}},
		{"older source", Inspection{StateOK: true, Versions: older, Problems: problems}, []Action{keep, clean}},
		{"older source, going back", Inspection{StateOK: true, Versions: back(older)}, []Action{keep, goBack, clean}},
		{"lost password", Inspection{StateOK: true, Versions: back(other), Blocked: "x"}, []Action{keep, clean}},
		{"no Docker", Inspection{StateOK: true, Versions: back(other), Locked: "x"}, []Action{keep}},
		{"not checked", Inspection{StateOK: true, Problems: problems}, []Action{keep, restore, change, clean}},
	} {
		if got := tt.i.Actions(); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}

	fio, out := answers("4")
	newer := back(other)
	newer.Distance = Distance{Known: true, Added: 1}
	got, err := AskAction(context.Background(), fio, Inspection{StateOK: true, Versions: newer})
	if err != nil || got != goBack {
		t.Errorf("answer 4 = %v, %v", got, err)
	}
	for _, want := range []string{"Update gostfix to 0.2.0 (bbbbbbbbbbbb)", "Go back to 0.1.0 (aaaaaaaaaaaa)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no choice %q:\n%s", want, out)
		}
	}
}

func TestReportVersions(t *testing.T) {
	o := installed(t, nil)
	for _, tt := range []struct {
		v         Versions
		want, not []string
	}{
		{Versions{Checked: true, Installed: oldBuild, Source: newBuild}, []string{"0.1.0 (aaaaaaaaaaaa)", "0.2.0 (bbbbbbbbbbbb)"}, []string{"up to date", "older"}},
		{Versions{Checked: true, Source: newBuild}, []string{"unknown", "0.2.0"}, []string{"up to date"}},
		{Versions{Checked: true, Installed: oldBuild, Source: oldBuild}, []string{"gostfix is up to date"}, []string{"older"}},
		{Versions{Checked: true, Installed: Build{Version: "0.3.0", Revision: "cccccccccccc", Format: 2}, Source: newBuild}, []string{"This source is older"}, []string{"up to date"}},
		{Versions{}, nil, []string{"This source", "up to date"}},
	} {
		i := inspect(t, o.DataDir)
		i.AddVersions(tt.v)
		if !reflect.DeepEqual(i.Versions, tt.v) {
			t.Fatalf("Versions = %+v", i.Versions)
		}
		report := i.Report()
		for _, want := range tt.want {
			if !strings.Contains(report, want) {
				t.Errorf("%+v: no %q in\n%s", tt.v, want, report)
			}
		}
		for _, not := range tt.not {
			if strings.Contains(report, not) {
				t.Errorf("%+v: %q in\n%s", tt.v, not, report)
			}
		}
	}
}

func planned(t *testing.T, o Options) []File {
	t.Helper()
	files, err := Plan(o, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func filePaths(files []File) []string {
	paths := []string{}
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	return paths
}

func TestPlanRecordsHashes(t *testing.T) {
	o := installed(t, nil)
	state, err := LoadState(o.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Generated) != 5 {
		t.Errorf("Generated = %v, want the five configuration files", state.Generated)
	}
	for path, hash := range state.Generated {
		if data, _ := os.ReadFile(filepath.Join(o.DataDir, path)); Hash(data) != hash {
			t.Errorf("the hash of %s is wrong", path)
		}
	}

	old := map[string]string{"config/main.cf": "old", "config/main.ini": "old"}
	got := Recorded(old, []File{{Path: "config/main.cf", Data: []byte("x")}, {Path: "config/main.ini.new", Data: []byte("x")}, {Path: certFile}})
	if want := map[string]string{"config/main.cf": Hash([]byte("x")), "config/main.ini": "old"}; !reflect.DeepEqual(got, want) || old["config/main.cf"] != "old" {
		t.Errorf("Recorded = %v, want %v, the argument is %v", got, want, old)
	}
}

func TestSelect(t *testing.T) {
	const mainCF = "config/main.cf"
	mine := func(t *testing.T, dir string) {
		path := filepath.Join(dir, mainCF)
		data, _ := os.ReadFile(path)
		writeTestFile(t, path, string(data)+"# mine\n")
	}
	otherPort := func(o *Options) { o.WebPort = 8443 }
	otherHost := func(o *Options) { o.Hostname = "mx.example.com" }
	forget := func(t *testing.T, dir string) { // as installed before the hashes were recorded
		o, err := LoadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		o.Generated = nil
		if err := SaveState(dir, o); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name             string
		prepare          func(t *testing.T, dir string)
		change           func(*Options)
		written, not     []string
		kept, new_, lost []string
	}{
		{name: "nothing changed", not: []string{mainCF, composeFile, stateFile}},
		{name: "new settings", change: otherPort, written: []string{composeFile}, not: []string{mainCF, stateFile}},
		{name: "new settings, no hashes", prepare: forget, change: otherHost, written: []string{composeFile, mainCF}},
		{name: "missing", prepare: func(t *testing.T, dir string) { _ = os.Remove(filepath.Join(dir, mainCF)) }, written: []string{mainCF}, not: []string{composeFile}},
		{name: "by hand, nothing new", prepare: mine, change: otherPort, written: []string{composeFile}, not: []string{mainCF, mainCF + ".new"}, kept: []string{mainCF}},
		{name: "by hand, no hashes", prepare: func(t *testing.T, dir string) { mine(t, dir); forget(t, dir) }, written: []string{mainCF + ".new"}, not: []string{mainCF}, kept: []string{mainCF}, new_: []string{mainCF + ".new"}},
		{name: "by hand, and it doesn't work any more", prepare: mine, change: otherHost, written: []string{mainCF, composeFile}, not: []string{mainCF + ".new"}, lost: []string{mainCF}},
		{name: "broken by hand", prepare: func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, composeFile), "x") }, written: []string{composeFile}, lost: []string{composeFile}},
		{name: "answers lost", prepare: func(t *testing.T, dir string) { mine(t, dir); _ = os.Remove(filepath.Join(dir, stateFile)) },
			written: []string{mainCF, composeFile, "config/main.ini"}, not: []string{stateFile}, lost: []string{mainCF}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := installed(t, nil)
			if tt.prepare != nil {
				tt.prepare(t, o.DataDir)
			}
			i := inspect(t, o.DataDir)
			next := i.Options
			next.DataDir = o.DataDir
			if !i.StateOK {
				next = o
			}
			if tt.change != nil {
				tt.change(&next)
			}
			s := i.Select(planned(t, next))
			paths := filePaths(s.Files)
			for _, want := range tt.written {
				if !slices.Contains(paths, want) {
					t.Errorf("%s isn't written: %q", want, paths)
				}
			}
			for _, not := range tt.not {
				if slices.Contains(paths, not) {
					t.Errorf("%s is written", not)
				}
			}
			for _, list := range []struct {
				name      string
				got, want []string
			}{{"kept", s.Kept, tt.kept}, {"new", s.New, tt.new_}, {"lost", s.Lost, tt.lost}} {
				if !slices.Equal(list.got, list.want) {
					t.Errorf("%s = %q, want %q", list.name, list.got, list.want)
				}
			}
		})
	}
}

// newTemplate lets a new version render path with one more line.
func newTemplate(t *testing.T, path string) {
	t.Helper()
	index := slices.IndexFunc(generatedFiles, func(g generatedFile) bool { return g.path == path })
	render := generatedFiles[index].render
	t.Cleanup(func() { generatedFiles[index].render = render })
	generatedFiles[index].render = func(o Options) ([]byte, error) {
		data, err := render(o)
		return append(data, "# of the new version\n"...), err
	}
}

// Files of a version without hashes are known from the first run on that finds
// them unchanged.
func TestMatchingFilesAreRecorded(t *testing.T) {
	const mainCF = "config/main.cf"
	o := installed(t, nil)
	i := inspect(t, o.DataDir)
	i.Options.Generated = nil
	files := planned(t, i.Options)
	if s := i.Select(files); slices.Contains(filePaths(s.Files), mainCF) {
		t.Fatalf("files = %q", filePaths(s.Files))
	}
	i.Options.Generated = Recorded(nil, i.Matching(files))
	newTemplate(t, mainCF)
	s := i.Select(planned(t, i.Options))
	if !slices.Contains(filePaths(s.Files), mainCF) || len(s.Kept)+len(s.New)+len(s.Lost) != 0 {
		t.Errorf("an untouched file counts as changed by hand: %q, %+v", filePaths(s.Files), s)
	}

	writeTestFile(t, filepath.Join(o.DataDir, mainCF), "mine")
	if slices.Contains(filePaths(i.Matching(files)), mainCF) {
		t.Error("a changed file matches")
	}
}

// The checks accept any port and mailbox mode, but the new answers have to work.
func TestSelectAppliesNewSettings(t *testing.T) {
	for path, change := range map[string]func(*Options){
		composeFile:       func(o *Options) { o.WebPort = 8443 },
		"config/main.ini": func(o *Options) { o.MailboxMode = MailboxMultiple },
	} {
		o := installed(t, nil)
		file := filepath.Join(o.DataDir, path)
		data, _ := os.ReadFile(file)
		writeTestFile(t, file, string(data)+"\n# mine\n")
		i := inspect(t, o.DataDir)
		next := i.Options
		change(&next)
		s := i.Select(planned(t, next))
		if !slices.Contains(filePaths(s.Files), path) || !slices.Equal(s.Lost, []string{path}) || len(s.Kept) != 0 {
			t.Errorf("%s: the new setting isn't applied: %q, %+v", path, filePaths(s.Files), s)
		}
	}
}

func TestReportUnfinishedAttempt(t *testing.T) {
	o := installed(t, nil)
	i := inspect(t, o.DataDir)
	b := Build{Version: "0.2.0", Revision: "222222222222", Format: 1}
	i.Options.Attempt = &Recovery{Build: Build{Version: "0.1.0", Revision: "aaaaaaaaaaaa", Format: 1}}
	i.AddVersions(Versions{Checked: true, Installed: b, Source: b})
	report := i.Report()
	if strings.Contains(report, "up to date") || !strings.Contains(report, "didn't finish, 0.1.0 (aaaaaaaaaaaa)") || !slices.Contains(i.Actions(), ActionRestore) {
		t.Errorf("actions = %v\n%s", i.Actions(), report)
	}
}

// A file that still works but isn't what the new version renders.
func TestSelectConflict(t *testing.T) {
	o := installed(t, nil)
	path := filepath.Join(o.DataDir, "config/main.cf")
	data, _ := os.ReadFile(path)
	writeTestFile(t, path, string(data)+"# mine\n")
	i := inspect(t, o.DataDir)
	newTemplate(t, "config/main.cf")
	s := i.Select(planned(t, i.Options))
	added := slices.IndexFunc(s.Files, func(f File) bool { return f.Path == "config/main.cf.new" })
	if added < 0 || !strings.Contains(string(s.Files[added].Data), "# of the new version") || slices.Contains(filePaths(s.Files), "config/main.cf") {
		t.Fatalf("files = %q", filePaths(s.Files))
	}
	if !slices.Equal(s.Kept, []string{"config/main.cf"}) || !slices.Equal(s.New, []string{"config/main.cf.new"}) || len(s.Lost) != 0 {
		t.Errorf("%+v", s)
	}
	if got := Recorded(i.Options.Generated, s.Files); !reflect.DeepEqual(got, i.Options.Generated) {
		t.Error("the hash of a kept file was replaced: the next update wouldn't notice it")
	}
}

func TestSelectSecretsAndCertificate(t *testing.T) {
	o := installed(t, external)
	i := inspect(t, o.DataDir)
	next := i.Options
	next.Mongo.Password, next.Hostname = "other", "mx.example.com"
	paths := filePaths(i.Select(planned(t, next)).Files)
	_, password := next.secretFiles()
	for _, want := range []string{password, certFile, keyFile} {
		if !slices.Contains(paths, want) {
			t.Errorf("%s isn't written: %q", want, paths)
		}
	}
}

func TestSameDatabase(t *testing.T) {
	container, ext := testOptions(t), testOptions(t)
	external(&ext)
	leftover := container
	leftover.Mongo.Host = "unused"
	host, port, user := ext, ext, ext
	host.Mongo.Host = "db2.example.com"
	port.Mongo.Port++
	user.Mongo.User, user.Mongo.Password = "x", "y"
	for _, tt := range []struct {
		name string
		a, b Options
		want bool
	}{
		{"container", container, container, true}, {"container, unused host", container, leftover, true},
		{"external", ext, ext, true}, {"other user", ext, user, true},
		{"container to external", container, ext, false}, {"external to container", ext, container, false},
		{"other host", ext, host, false}, {"other port", ext, port, false},
	} {
		if got := tt.a.SameDatabase(tt.b); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

// backupOf writes a backup that has only the state.
func backupOf(t *testing.T, o Options) string {
	t.Helper()
	dir := t.TempDir()
	if err := SaveState(dir, o); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAttempt(t *testing.T) {
	o := testOptions(t)
	a, b, c := Recovery{Build: oldBuild, ImageID: "A", Backup: "/a"}, Recovery{Build: newBuild, ImageID: "B", Backup: "/b"}, Recovery{ImageID: "C", Backup: "/c"}

	o.BeginAttempt(a)
	if o.Attempt == nil || *o.Attempt != a || o.Previous != nil {
		t.Fatalf("after the first: %+v, %+v", o.Attempt, o.Previous)
	}
	o.BeginAttempt(c) // the first run failed: C never worked
	if *o.Attempt != a {
		t.Errorf("the last working installation is forgotten: %+v", o.Attempt)
	}
	if !o.FinishAttempt(newBuild, "B") || o.Attempt != nil || o.Previous == nil || *o.Previous != a || o.Installed == nil || *o.Installed != newBuild {
		t.Errorf("after the update: %+v, %+v, %+v", o.Attempt, o.Previous, o.Installed)
	}

	o.BeginAttempt(b) // a change of settings
	if o.FinishAttempt(newBuild, "B") || o.Attempt != nil || *o.Previous != a {
		t.Errorf("after the change: %+v, %+v", o.Attempt, o.Previous)
	}

	o.BeginAttempt(Recovery{Build: newBuild, Backup: "/b"}) // the image is gone
	if o.FinishAttempt(newBuild, "C") || o.Attempt != nil || *o.Previous != a {
		t.Errorf("without an image: %+v, %+v", o.Attempt, o.Previous)
	}
}

func TestMarkUsed(t *testing.T) {
	container, e1, e2 := testOptions(t), testOptions(t), testOptions(t)
	external(&e1)
	external(&e2)
	e2.Mongo.Host = "db2.example.com"
	for _, tt := range []struct {
		name              string
		backup, now       Options
		migrate           bool
		allData, external bool
	}{
		{"container", container, container, false, false, false},
		{"container migrated", container, container, true, true, false},
		{"external", e1, e1, false, false, true},
		{"external migrated", e1, e1, true, true, true},
		{"another external", e1, e2, false, true, false},
		{"another external migrated", e1, e2, true, true, false},
		{"container to external", container, e1, false, true, false},
		{"external to container", e1, container, true, true, false},
	} {
		o := tt.now
		o.Migrate = tt.migrate
		o.Attempt = &Recovery{Backup: backupOf(t, tt.backup)}
		previous := *o.Attempt
		o.Previous = &previous
		o.MarkUsed()
		for name, r := range map[string]*Recovery{"Attempt": o.Attempt, "Previous": o.Previous} {
			if r.AllData != tt.allData || r.External != tt.external {
				t.Errorf("%s, %s: %+v", tt.name, name, *r)
			}
		}

		// They never become safe again.
		o.Attempt.AllData, o.Attempt.External = true, true
		o.MarkUsed()
		if !o.Attempt.AllData || !o.Attempt.External {
			t.Errorf("%s: cleared: %+v", tt.name, *o.Attempt)
		}
	}

	// A hand-written installation has no state, but it uses the same database.
	o := RecoverOptions(writeHandWritten(t, handWritten))
	o.Attempt = &Recovery{Backup: writeHandWritten(t, handWritten)}
	if o.MarkUsed(); o.Attempt.AllData || !o.Attempt.External {
		t.Errorf("hand-written: %+v", *o.Attempt)
	}

	o = container
	o.MarkUsed() // nothing to mark
	o.Previous = &Recovery{Backup: filepath.Join(t.TempDir(), "gone")}
	o.MarkUsed()
	if !o.Previous.AllData || !o.Previous.External {
		t.Errorf("a backup that can't be read isn't safe: %+v", *o.Previous)
	}
}

func TestRestoredState(t *testing.T) {
	present := testOptions(t)
	present.WebPort = 8443
	present.Attempt = &Recovery{ImageID: "B", Backup: "/b", AllData: true}
	present.Previous = &Recovery{ImageID: "A", Backup: "/a", AllData: true, External: true}
	backup := testOptions(t)
	backup.Previous = &Recovery{ImageID: "A", Backup: "/a"}

	got := present.RestoredState(backup, true)
	if got.WebPort != backup.WebPort || got.Attempt != nil {
		t.Errorf("not the state of the backup: %+v", got)
	}
	// The data of B is consistent again, but the external database of A was used.
	if want := (Recovery{ImageID: "A", Backup: "/a", External: true}); got.Previous == nil || *got.Previous != want {
		t.Errorf("Previous = %+v, want %+v", got.Previous, want)
	}
	if !present.Previous.AllData || backup.Previous.External {
		t.Error("the arguments were changed")
	}

	backup.Previous = nil
	if got := present.RestoredState(backup, true); got.Previous == nil || *got.Previous != *present.Previous {
		t.Errorf("without knowledge the present values count: %+v", got.Previous)
	}
	backup.Previous = &Recovery{ImageID: "0", Backup: "/0"}
	if got := present.RestoredState(backup, false); got.Previous != nil || got.Attempt != nil {
		t.Errorf("going back from a finished update: %+v, %+v", got.Attempt, got.Previous)
	}
}

func TestRecoveryIsUsable(t *testing.T) {
	images := func(ids ...string) Runner {
		return &recordingRunner{run: func(line string, _ io.Reader, out io.Writer) error {
			for _, id := range ids {
				if strings.HasSuffix(line, " "+id) {
					_, _ = io.WriteString(out, id+"\n")
					return nil
				}
			}
			if strings.HasPrefix(line, "docker image") {
				return errors.New("no such image")
			}
			return nil
		}}
	}
	dir := t.TempDir()
	attempt, previous := &Recovery{ImageID: "sha256:b", Backup: dir}, &Recovery{ImageID: "sha256:a", Backup: dir}
	gone := &Recovery{ImageID: "sha256:b", Backup: filepath.Join(dir, "gone")}
	for _, tt := range []struct {
		name string
		o    Options
		r    Runner
		want *Recovery
	}{
		{"none", Options{}, images(), nil},
		{"previous", Options{Previous: previous}, images("sha256:a"), previous},
		{"attempt first", Options{Attempt: attempt, Previous: previous}, images("sha256:a", "sha256:b"), attempt},
		{"image is gone", Options{Previous: previous}, images(), nil},
		{"backup is gone", Options{Attempt: gone}, images("sha256:b"), nil},
		{"never had an image", Options{Attempt: &Recovery{Backup: dir}}, images(), nil},
		// Its flags were updated together with those of the attempt.
		{"attempt can't be used", Options{Attempt: gone, Previous: previous}, images("sha256:a", "sha256:b"), previous},
	} {
		if got := tt.o.Recovery(context.Background(), tt.r); got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestInstalledMongoTag(t *testing.T) {
	o := installed(t, nil)
	compose := filepath.Join(o.DataDir, composeFile)
	replaceInFile(t, compose, "image: mongo:9.0", "image: mongo:7.0")
	i := inspect(t, o.DataDir)
	if i.Options.MongoTag != "7.0" || !strings.Contains(strings.Join(i.Notes, "\n"), "MongoDB") {
		t.Fatalf("tag = %q, notes = %q", i.Options.MongoTag, i.Notes)
	}
	data, err := RenderCompose(i.Options)
	if err != nil || MongoTag(data) != "7.0" {
		t.Errorf("an update would change the major version of MongoDB: %v\n%s", err, data)
	}
	if len(i.Problems) != 0 {
		t.Errorf("problems = %+v", i.Problems)
	}

	replaceInFile(t, compose, "image: mongo:7.0", "image: mongo:9.0.4")
	if i := inspect(t, o.DataDir); i.Options.MongoTag != "" {
		t.Errorf("the same major version is kept as %q", i.Options.MongoTag)
	}
}
