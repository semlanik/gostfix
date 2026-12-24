package wizard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// installed writes a complete installation that was started before.
func installed(t *testing.T, change func(*Options)) Options {
	t.Helper()
	o := testOptions(t)
	if change != nil {
		change(&o)
	}
	install(t, o)
	written, err := LoadState(o.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	o.Generated = written.Generated
	o.MarkUserCreated()
	if err := SaveState(o.DataDir, o); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"db/WiredTiger", "mail/vmailbox.lmdb", "queue/pid/master.pid"} {
		writeTestFile(t, filepath.Join(o.DataDir, path), "x")
	}
	return o
}

func inspect(t *testing.T, dir string) Inspection {
	t.Helper()
	i, err := Inspect(dir, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func problemPaths(i Inspection) []string {
	paths := []string{}
	for _, p := range i.Problems {
		paths = append(paths, p.Path)
	}
	return paths
}

func replaceInFile(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s doesn't contain %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), old, new)), 0600); err != nil {
		t.Fatal(err)
	}
}

func external(o *Options) {
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017, User: "gostfix", Password: "secret"}
}

func TestInspectHealthy(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"container": nil,
		"external":  external,
		"external without user": func(o *Options) {
			external(o)
			o.Mongo.User, o.Mongo.Password = "", ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := installed(t, change)
			i := inspect(t, o.DataDir)
			if !i.StateOK || len(i.Problems)+len(i.Notes) != 0 || i.Blocked+i.Locked != "" || i.Ask != (Missing{}) {
				t.Errorf("%+v", i)
			}
			if i.Options.Domain != "example.com" || i.Options.DataDir != o.DataDir || i.Options.needsUser() {
				t.Errorf("options = %+v", i.Options)
			}
			if want := []Action{ActionKeep, ActionChange, ActionClean}; !slices.Equal(i.Actions(), want) {
				t.Errorf("actions = %v, want %v", i.Actions(), want)
			}
			if !strings.Contains(i.Report(), i.Options.Summary()) {
				t.Errorf("the report has no summary:\n%s", i.Report())
			}
		})
	}
}

func TestInspectFindsProblems(t *testing.T) {
	remove := func(names ...string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			for _, name := range names {
				if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	write := func(name, content string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, name), content) }
	}
	replace := func(name, old, new string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { replaceInFile(t, filepath.Join(dir, name), old, new) }
	}
	tests := []struct {
		name   string
		change func(*Options)
		damage func(*testing.T, string)
		want   []string // paths of the problems
		ask    Missing
	}{
		{"main.ini missing", nil, remove("config/main.ini"), []string{"config/main.ini"}, Missing{}},
		{"config missing", nil, remove("config"), []string{"config/main.ini", "config/gostfix.json", "config/main.cf", "config/master.cf"}, Missing{}},
		{"invalid mailbox mode", nil, replace("config/main.ini", "= single", "= some"), []string{"config/main.ini"}, Missing{}},
		{"no mailbox map", nil, replace("config/main.cf", "virtual_mailbox_maps", "#"), []string{"config/main.cf"}, Missing{}},
		{"broken json", nil, write("config/gostfix.json", "{"), []string{"config/gostfix.json"}, Missing{}},
		{"empty master.cf", nil, write("config/master.cf", ""), []string{"config/master.cf"}, Missing{}},
		{"compose without service", nil, write("compose.yaml", "name: gostfix\n"), []string{"compose.yaml"}, Missing{}},
		{"queue missing", nil, remove("queue"), []string{"queue"}, Missing{}},
		{"mail missing", nil, remove("mail"), []string{"mail"}, Missing{}},
		{"database missing", nil, remove("db"), []string{"db"}, Missing{UserPassword: true}},
		{"database empty", nil, remove("db/WiredTiger"), []string{"db"}, Missing{UserPassword: true}},
		{"database and password lost", nil, remove("db", "secrets"), []string{"secrets/container-dbuser", "secrets/container-dbpassword", "db"}, Missing{UserPassword: true}},
		{"certificate missing", nil, remove("certs"), []string{"certs/fullchain.pem"}, Missing{}},
		{"key of another certificate", nil, write("certs/privkey.pem", "x"), []string{"certs/fullchain.pem"}, Missing{}},
		{"external password missing", external, remove("secrets/external-dbpassword"), []string{"secrets/external-dbpassword"}, Missing{MongoPassword: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := installed(t, tt.change)
			tt.damage(t, o.DataDir)
			i := inspect(t, o.DataDir)
			if got := problemPaths(i); !slices.Equal(got, tt.want) {
				t.Errorf("problems = %+v, want %q", i.Problems, tt.want)
			}
			if !i.StateOK || i.Blocked+i.Locked != "" || i.Ask != tt.ask {
				t.Errorf("%+v", i)
			}
			if i.Options.needsUser() != tt.ask.UserPassword {
				t.Errorf("needsUser = %v", i.Options.needsUser())
			}
			if want := []Action{ActionKeep, ActionRestore, ActionChange, ActionClean}; !slices.Equal(i.Actions(), want) {
				t.Errorf("actions = %v, want %v", i.Actions(), want)
			}
			for _, p := range i.Problems {
				if p.Text == "" || !strings.Contains(i.Report(), p.Text) {
					t.Errorf("the report misses %+v:\n%s", p, i.Report())
				}
			}
		})
	}
}

func TestInspectUnfinishedDeployment(t *testing.T) {
	o := testOptions(t)
	install(t, o)
	i := inspect(t, o.DataDir)
	if !i.StateOK || len(i.Problems) != 1 || !i.Ask.UserPassword || !slices.Contains(i.Actions(), ActionRestore) {
		t.Errorf("%+v", i)
	}
}

func TestInspectLostPasswordBlocks(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"missing": os.Remove,
		"empty":   func(path string) error { return os.Truncate(path, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			o := installed(t, nil)
			if err := damage(filepath.Join(o.DataDir, "secrets", "container-dbpassword")); err != nil {
				t.Fatal(err)
			}
			i := inspect(t, o.DataDir)
			if i.Blocked == "" || !strings.Contains(i.Report(), i.Blocked) {
				t.Errorf("not blocked: %+v", i)
			}
			if want := []Action{ActionKeep, ActionClean}; !slices.Equal(i.Actions(), want) {
				t.Errorf("actions = %v, want %v", i.Actions(), want)
			}
		})
	}
}

func TestInspectCertificateFiles(t *testing.T) {
	cert, key := writeTestPair(t, "mail.example.com", "example.com", testNow)
	o := installed(t, func(o *Options) { o.Cert = CertOptions{Mode: CertFiles, CertFile: cert, KeyFile: key} })
	if err := os.RemoveAll(filepath.Join(o.DataDir, "certs")); err != nil {
		t.Fatal(err)
	}
	if i := inspect(t, o.DataDir); len(i.Problems) != 1 || i.Ask.Certificate {
		t.Errorf("the originals exist: %+v", i)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if i := inspect(t, o.DataDir); len(i.Problems) != 1 || !i.Ask.Certificate {
		t.Errorf("the originals are gone: %+v", i)
	}

	o = installed(t, func(o *Options) {
		c, k := writeTestPair(t, "mail.example.com", "example.com", testNow)
		o.Cert = CertOptions{Mode: CertFiles, CertFile: c, KeyFile: k}
	})
	writeTestFile(t, o.Cert.KeyFile, "broken")
	i := inspect(t, o.DataDir)
	if len(i.Problems) != 0 || i.Ask.Certificate {
		t.Errorf("the installed pair is fine: %+v", i)
	}
	if _, err := Plan(i.Options, testNow); err != nil {
		t.Errorf("can't be repaired with the installed pair: %v", err)
	}
}

func TestInspectNotes(t *testing.T) {
	o := installed(t, nil)
	replaceInFile(t, filepath.Join(o.DataDir, "config", "main.cf"), "26214400", "52428800")
	i := inspect(t, o.DataDir)
	if len(i.Problems) != 0 || len(i.Notes) != 1 || !strings.Contains(i.Notes[0], "config/main.cf") || !strings.Contains(i.Report(), i.Notes[0]) {
		t.Errorf("%+v", i)
	}

	o = installed(t, nil)
	soon, err := Inspect(o.DataDir, testNow.Add(810*24*time.Hour))
	if err != nil || len(soon.Problems) != 0 || len(soon.Notes) != 1 {
		t.Errorf("certificate that expires soon: %+v, %v", soon, err)
	}
}

func TestInspectOpenDirectory(t *testing.T) {
	o := installed(t, nil)
	if err := os.Chmod(o.DataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if i := inspect(t, o.DataDir); len(i.Problems) != 1 || i.Problems[0].Path != "" {
		t.Errorf("%+v", i.Problems)
	}
}

func TestInspectLostState(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"missing": os.Remove,
		"broken":  func(path string) error { return os.WriteFile(path, []byte("{"), 0600) },
		"invalid": func(path string) error { return os.WriteFile(path, []byte(`{"domain":"example.com"}`), 0600) },
	} {
		t.Run(name, func(t *testing.T) {
			o := installed(t, func(o *Options) { o.MailboxMode = MailboxMultiple })
			if err := damage(filepath.Join(o.DataDir, stateFile)); err != nil {
				t.Fatal(err)
			}
			if state, err := InspectDataDir(o.DataDir); state != DirInstalled || err != nil {
				t.Errorf("InspectDataDir = %v, %v", state, err)
			}
			i := inspect(t, o.DataDir)
			if i.StateOK || !slices.Contains(problemPaths(i), stateFile) || i.Options.Hostname != "mail.example.com" || i.Options.MailboxMode != MailboxMultiple {
				t.Errorf("%+v", i)
			}
			if want := []Action{ActionKeep, ActionRestore, ActionClean}; !slices.Equal(i.Actions(), want) {
				t.Errorf("actions = %v, want %v", i.Actions(), want)
			}
			if files := []File{{Path: "a"}, {Path: stateFile}}; len(i.Repair(files)) != 2 {
				t.Error("without the answers all files have to be written")
			}
		})
	}
}

func TestInspectRepair(t *testing.T) {
	o := installed(t, nil)
	if err := os.Remove(filepath.Join(o.DataDir, "config", "master.cf")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.DataDir, keyFile), nil, 0600); err != nil {
		t.Fatal(err)
	}
	replaceInFile(t, filepath.Join(o.DataDir, "config", "main.cf"), "26214400", "52428800")
	i := inspect(t, o.DataDir)
	files, err := Plan(i.Options, testNow)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range i.Repair(files) {
		paths = append(paths, f.Path)
	}
	if want := []string{"config/master.cf", certFile, keyFile, stateFile}; !slices.Equal(paths, want) {
		t.Fatalf("repairs %q, want %q", paths, want)
	}
	if err := WriteFiles(o.DataDir, i.Repair(files)); err != nil {
		t.Fatal(err)
	}
	if i := inspect(t, o.DataDir); len(i.Problems) != 0 || len(i.Notes) != 1 {
		t.Errorf("after the repair: %+v", i)
	}
}

func TestInspectChangesNothing(t *testing.T) {
	o := installed(t, nil)
	if err := os.Remove(filepath.Join(o.DataDir, composeFile)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadDir(o.DataDir)
	inspect(t, o.DataDir)
	after, _ := os.ReadDir(o.DataDir)
	if len(before) != len(after) {
		t.Errorf("before %v, after %v", before, after)
	}
}

func TestInspectContainers(t *testing.T) {
	o := installed(t, nil)
	running := []Container{
		{ID: "1", Service: serviceMongo, Dir: o.DataDir, Running: true},
		{ID: "2", Service: serviceGostfix, Dir: o.DataDir, Running: true},
	}
	i := inspect(t, o.DataDir)
	i.AddContainers(running, true)
	if len(i.Problems)+len(i.Notes) != 0 {
		t.Errorf("%+v", i)
	}

	i = inspect(t, o.DataDir)
	i.AddContainers([]Container{{ID: "1", Service: serviceMongo, Dir: o.DataDir}, {ID: "2", Service: serviceGostfix, Dir: o.DataDir, Running: true, OneOff: true}}, false)
	if len(i.Problems) != 3 || !slices.Contains(i.Actions(), ActionRestore) {
		t.Errorf("no image, one stopped, one missing: %+v", i.Problems)
	}

	running[1].Dir = "/srv/other"
	i = inspect(t, o.DataDir)
	i.AddContainers(running, true)
	if len(i.Notes) != 1 || !strings.Contains(i.Notes[0], "/srv/other") {
		t.Errorf("container of another directory: %+v", i)
	}
}

func TestInspectWithoutDocker(t *testing.T) {
	o := installed(t, nil)
	i := inspect(t, o.DataDir)
	i.NoContainers(ErrNoDaemon)
	if i.Locked == "" || !strings.Contains(i.Report(), i.Locked) || !slices.Equal(i.Actions(), []Action{ActionKeep}) {
		t.Errorf("containers may be running: %+v", i)
	}

	o = testOptions(t)
	install(t, o)
	i = inspect(t, o.DataDir)
	i.NoContainers(ErrNoDaemon)
	if i.Locked == "" || !slices.Equal(i.Actions(), []Action{ActionKeep}) {
		t.Errorf("empty directories don't prove that no container runs: %+v", i)
	}
}

// installedWithCertbot has the certificate of certbot in its data directory.
func installedWithCertbot(t *testing.T) Options {
	t.Helper()
	letsEncrypt(t)
	issue(t, "mail.example.com", "mail.example.com", realIssuer, testNow)
	return installed(t, func(o *Options) {
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Name: "mail.example.com"}
		files, err := CertificateFiles(*o, testNow)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			writeTestFile(t, filepath.Join(o.DataDir, f.Path), string(f.Data))
		}
		if err := InstallHook(*o); err != nil {
			t.Fatal(err)
		}
	})
}

func TestInspectLetsEncrypt(t *testing.T) {
	check := func(name string, o Options, ask Missing, certName string, want ...string) {
		t.Helper()
		i := inspect(t, o.DataDir)
		var texts []string
		for _, p := range i.Problems {
			texts = append(texts, p.Text)
		}
		if len(texts) != len(want) || !i.StateOK || i.Ask != ask || i.Options.Cert.Name != certName {
			t.Errorf("%s: problems %q, ask %+v, certificate %q", name, texts, i.Ask, i.Options.Cert.Name)
			return
		}
		for n := range want {
			if !strings.Contains(texts[n], want[n]) {
				t.Errorf("%s: problem %q, want %q", name, texts[n], want[n])
			}
		}
	}
	const host = "mail.example.com"
	o := installedWithCertbot(t)
	check("complete", o, Missing{}, host)
	if err := RemoveHook(o.DataDir); err != nil {
		t.Fatal(err)
	}
	check("no hook", o, Missing{}, host, "renew")
	if err := os.RemoveAll(filepath.Join(LetsEncryptDir, "live")); err != nil {
		t.Fatal(err)
	}
	check("certbot lost it", o, Missing{Certbot: true}, "", "certbot")
	if err := os.RemoveAll(filepath.Join(o.DataDir, "certs")); err != nil {
		t.Fatal(err)
	}
	check("no copy", o, Missing{Certbot: true}, "", "certificate", "certbot")
}

func TestInspectLetsEncryptWithoutRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	o := installedWithCertbot(t)
	live, key := filepath.Join(LetsEncryptDir, "live"), filepath.Join(o.DataDir, keyFile)
	defer os.Chmod(live, 0700)
	for _, path := range []string{live, key} {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		i := inspect(t, o.DataDir)
		if len(i.Problems) != 0 || len(i.Notes) == 0 || i.Options.Cert.Name != "mail.example.com" || i.Ask != (Missing{}) {
			t.Errorf("%s isn't readable: %+v", path, i)
		}
	}
}

func TestInspectHandWritten(t *testing.T) {
	letsEncrypt(t)
	issue(t, "mail.example.com", "mail.example.com", realIssuer, testNow)
	i := inspect(t, writeHandWritten(t, handWritten))
	if i.Adoption == nil || i.StateOK || len(i.Problems) != 0 || i.Blocked != "" {
		t.Fatalf("%+v", i)
	}
	for _, source := range []Build{oldBuild, newBuild} {
		i.AddVersions(Versions{Checked: true, Installed: oldBuild, Source: source})
		if want := []Action{ActionKeep, ActionTakeOver, ActionClean}; !slices.Equal(i.Actions(), want) {
			t.Errorf("actions = %v, want %v", i.Actions(), want)
		}
	}
	i.AddVersions(Versions{Checked: true, Installed: Build{Format: 3}, Source: newBuild})
	if want := []Action{ActionKeep, ActionClean}; !slices.Equal(i.Actions(), want) {
		t.Errorf("older source: actions = %v, want %v", i.Actions(), want)
	}
	dir := writeHandWritten(t, handWritten)
	writeTestFile(t, filepath.Join(dir, overrideFile), "services: {}\n")
	i = inspect(t, dir)
	i.AddVersions(Versions{Checked: true, Installed: oldBuild, Source: newBuild})
	if want := []Action{ActionKeep, ActionClean}; !slices.Equal(i.Actions(), want) || !strings.Contains(i.Report(), i.Adoption.Conflict) {
		t.Errorf("conflict: actions = %v, want %v\n%s", i.Actions(), want, i.Report())
	}
}

func TestSelectHandWritten(t *testing.T) {
	letsEncrypt(t)
	dir := writeHandWritten(t, handWritten)
	cf := filepath.Join(dir, "config", "main.cf")
	data, _ := os.ReadFile(cf)
	writeTestFile(t, cf, "# mine\n"+string(data))
	i := inspect(t, dir)
	paths := func(o Options) (Selection, []string) {
		o.SourceDir, o.User = "/src", UserOptions{Email: "alice@example.com"}
		o.MarkUserCreated()
		files, err := Plan(o, testNow)
		if err != nil {
			t.Fatal(err)
		}
		s := i.Select(files)
		var written []string
		for _, f := range s.Files {
			written = append(written, f.Path)
		}
		return s, written
	}
	s, written := paths(i.Options)
	if want := []string{composeFile, "secrets/external-dbuser", "secrets/external-dbpassword"}; !slices.Equal(written, want) {
		t.Errorf("written = %q, want %q", written, want)
	}
	if want, _ := RenderPostfixMain(i.Options); s.Rendered["config/main.cf"] != Hash(want) || !slices.Equal(s.Kept, []string{"config/main.cf"}) {
		t.Errorf("rendered %q, kept %q", s.Rendered, s.Kept)
	}
	o := i.Options
	o.Delivery = DeliveryFile
	if s, written := paths(o); !slices.Contains(written, "config/main.cf") || !slices.Contains(s.Lost, "config/main.cf") {
		t.Errorf("other answers: written %q, lost %q", written, s.Lost)
	}
}
