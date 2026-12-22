package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gostfix/wizard"
)

// fakeDocker behaves like Docker with an installation whose containers run.
type fakeDocker struct {
	fakeRunner
	dir     string
	stopped bool
	noStop  bool                 // "docker stop" has no effect
	hook    func(command string) // called before every command

	startErr error // what is wrong with the context of "docker start"
}

func (f *fakeDocker) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	command := strings.Join(append([]string{name}, args...), " ")
	if f.hook != nil {
		f.hook(command)
	}
	if f.fail == "" || !strings.Contains(command, f.fail) {
		switch {
		case strings.HasPrefix(command, "docker ps "):
			f.commands = append(f.commands, command)
			state := "running"
			if f.stopped {
				state = "exited"
			}
			for i, service := range []string{"gostfix", "mongo"} {
				_, _ = io.WriteString(out, string(rune('a'+i))+"|"+state+"|gostfix|"+service+"|False|"+f.dir+"\n")
			}
			return nil
		case strings.Contains(command, "cp -a /source/. /backup/"):
			f.commands = append(f.commands, command)
			return copyMounts(args)
		case strings.HasPrefix(command, "docker stop "):
			f.stopped = !f.noStop
		case strings.HasPrefix(command, "docker start "):
			if deadline, ok := ctx.Deadline(); ctx.Err() != nil || !ok || time.Until(deadline) > 2*time.Minute {
				f.startErr = errors.New("containers have to be started with a context that isn't cancelled and ends within 2 minutes")
				return f.startErr
			}
			f.stopped = false
		}
	}
	return f.fakeRunner.Run(ctx, stdin, out, name, args...)
}

// copyMounts copies what is mounted at /source to the directory mounted at /backup.
func copyMounts(args []string) error {
	mounts := map[string]string{}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "type=bind,") {
			continue
		}
		fields, err := csv.NewReader(strings.NewReader(arg)).Read()
		if err != nil {
			return err
		}
		var source, target string
		for _, field := range fields {
			if value, ok := strings.CutPrefix(field, "source="); ok {
				source = value
			} else if value, ok := strings.CutPrefix(field, "target="); ok {
				target = value
			}
		}
		mounts[target] = source
	}
	if mounts["/source"] == "" || mounts["/backup"] == "" {
		return fmt.Errorf("mounts of the copy: %q", mounts)
	}
	return os.CopyFS(mounts["/backup"], os.DirFS(mounts["/source"]))
}

func TestCopyMounts(t *testing.T) {
	from, to := filepath.Join(t.TempDir(), "a, b"), filepath.Join(t.TempDir(), `"to"`)
	for _, dir := range []string{from, to} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mount := func(fields ...string) string {
		var b strings.Builder
		w := csv.NewWriter(&b)
		_ = w.Write(append([]string{"type=bind"}, fields...))
		w.Flush()
		return strings.TrimSuffix(b.String(), "\n")
	}
	writeFile(t, filepath.Join(from, "file"), "text")
	err := copyMounts([]string{
		"--mount", mount("source="+from, "target=/source", "readonly"), "--mount", mount("source="+to, "target=/backup"),
	})
	if data, _ := os.ReadFile(filepath.Join(to, "file")); err != nil || string(data) != "text" {
		t.Errorf("copied %q, %v", data, err)
	}
}

func (f *fakeDocker) index(part string) int {
	return slices.IndexFunc(f.commands, func(c string) bool { return strings.Contains(c, part) })
}

// existing installs into a new directory, as if the containers had run.
func existing(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if out, err := runWizard(t, &fakeRunner{}, nil, firstRun(dir)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "users")
	writeFile(t, filepath.Join(dir, "mail", "alice"), "mail")
	return dir, &fakeDocker{dir: dir}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func backups(t *testing.T, dir string) []string {
	t.Helper()
	names, err := filepath.Glob(dir + "-*")
	if err != nil {
		t.Fatal(err)
	}
	return names
}

var backupName = regexp.MustCompile(`data-\d{4}-\d\d-\d\d-\d{6}-backup$`)

// oneBackup returns the only backup, it has to be complete, protected and announced.
func oneBackup(t *testing.T, dir, out string) string {
	t.Helper()
	names := backups(t, dir)
	if len(names) != 1 || !backupName.MatchString(names[0]) {
		t.Fatalf("backups = %q", names)
	}
	if info, err := os.Stat(names[0]); err != nil || info.Mode().Perm() != 0700 {
		t.Errorf("mode of the backup: %v, %v", info, err)
	}
	for name, content := range map[string]string{"db/WiredTiger": "users", "mail/alice": "mail"} {
		if data, _ := os.ReadFile(filepath.Join(names[0], name)); string(data) != content {
			t.Errorf("%s in the backup = %q, want %q", name, data, content)
		}
	}
	if strings.Count(out, names[0]) < 2 {
		t.Errorf("the backup isn't mentioned before and after:\n%s", out)
	}
	return names[0]
}

func TestExistingKeep(t *testing.T) {
	dir, docker := existing(t)
	before, _ := os.Stat(filepath.Join(dir, "gostfixwizard.json"))
	out, err := runWizard(t, docker, nil, dir, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"existing installation", "Mail domain:", "example.com", "alice@example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output misses %q:\n%s", want, out)
		}
	}
	after, _ := os.Stat(filepath.Join(dir, "gostfixwizard.json"))
	if !after.ModTime().Equal(before.ModTime()) || len(backups(t, dir)) != 0 {
		t.Error("something was written")
	}
	for _, command := range docker.commands {
		if !readOnly.MatchString(command) {
			t.Errorf("unexpected command %q", command)
		}
	}
}

func TestExistingRestore(t *testing.T) {
	dir, docker := existing(t)
	config := filepath.Join(dir, "config", "main.cf")
	data, _ := os.ReadFile(config)
	writeFile(t, config, string(data)+"# mine\n")
	if err := os.Remove(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") {
			if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err == nil {
				t.Error("changed before the backup")
			}
			if !docker.stopped {
				t.Error("copied while the containers run")
			}
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	oneBackup(t, dir, out)
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Error(err)
	}
	if data, _ := os.ReadFile(config); !strings.Contains(string(data), "# mine") {
		t.Error("the manual change is lost")
	}
	if stop, copied, up := docker.index("docker stop"), docker.index("/source"), docker.index("--force-recreate"); stop < 0 || copied < stop || up < copied {
		t.Errorf("wrong order: %q", docker.commands)
	}
	if docker.index("user add") >= 0 {
		t.Error("the existing user was touched")
	}
}

func TestExistingRestoreWithoutImage(t *testing.T) {
	dir, docker := existing(t)
	compose := filepath.Join(dir, "compose.yaml")
	if err := os.Remove(compose); err != nil {
		t.Fatal(err)
	}
	docker.fail = "docker image inspect"
	copied := false
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") {
			copied = true
			if !strings.Contains(command, " alpine:3.23 ") || strings.Contains(command, "gostfix:local") {
				t.Errorf("the backup needs an image that can be downloaded: %q", command)
			}
			if _, err := os.Stat(compose); err == nil {
				t.Error("changed before the backup")
			}
		}
	}
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !copied {
		t.Errorf("nothing was copied: %q", docker.commands)
	}
	oneBackup(t, dir, out)
	if _, err := os.Stat(compose); err != nil {
		t.Error(err)
	}
}

func TestExistingClean(t *testing.T) {
	dir, docker := existing(t)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	docker.hook = func(command string) {
		if strings.HasPrefix(command, "docker stop ") {
			if data, _ := os.ReadFile(filepath.Join(dir, "db", "WiredTiger")); string(data) != "users" || len(backups(t, dir)) != 0 {
				t.Error("moved before the containers were stopped")
			}
		}
	}
	// Keep, restore (open directory), change, clean.
	lines := append([]string{dir, "4", "example.org"}, firstRun(dir)[2:]...)
	lines[slices.Index(lines, "alice@example.com")] = "bob@example.org"
	out, err := runWizard(t, docker, nil, lines...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	backup := oneBackup(t, dir, out)
	for _, name := range []string{"db/WiredTiger", "mail/alice"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s is in the new installation", name)
		}
	}
	if docker.index("docker stop") < 0 {
		t.Errorf("moved without stopping: %q", docker.commands)
	}
	old, _ := os.ReadFile(filepath.Join(backup, "secrets", "container-dbpassword"))
	fresh, _ := os.ReadFile(filepath.Join(dir, "secrets", "container-dbpassword"))
	if len(fresh) == 0 || string(old) == string(fresh) {
		t.Errorf("old password %q, new %q", old, fresh)
	}
	if docker.index("/source") >= 0 {
		t.Error("the data was copied instead of moved")
	}
	if docker.index("user add bob@example.org") < 0 {
		t.Errorf("no new user: %q", docker.commands)
	}
}

// snapshot describes everything in dir.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintln(&b, path, info.Mode())
		if entry.Type().IsRegular() {
			data, err := os.ReadFile(path)
			fmt.Fprintf(&b, "%v %q\n", info.ModTime(), data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

var readOnly = regexp.MustCompile(`^docker (info|ps|image inspect)( |$)`)

func TestExistingNothingWithoutConfirmation(t *testing.T) {
	for name, answers := range map[string][]string{
		"restore": {"2", "n"},
		"change":  {"3", "", "", "8443", "", "", "", "", "", "n"},
		"clean":   {"4", "example.com", "", "", "1", "", "1", "alice@example.com", "", "", "", "3", "n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			if err := os.Chmod(dir, 0755); err != nil { // something to restore
				t.Fatal(err)
			}
			parent := filepath.Dir(dir)
			before := snapshot(t, parent)
			out, err := runWizard(t, docker, nil, append([]string{dir}, answers...)...)
			if !errors.Is(err, wizard.ErrAborted) {
				t.Errorf("err = %v, want ErrAborted\n%s", err, out)
			}
			// Nothing was done, so this is what the user reads before the answer.
			if !announcedBackup.MatchString(out) || !strings.Contains(out, "mail server is stopped") {
				t.Errorf("the backup or the downtime isn't announced:\n%s", out)
			}
			if strings.Contains(out, "external MongoDB") {
				t.Errorf("there is no external MongoDB:\n%s", out)
			}
			if after := snapshot(t, parent); after != before {
				t.Errorf("changed without confirmation, before:\n%s\nafter:\n%s", before, after)
			}
			for _, command := range docker.commands {
				if !readOnly.MatchString(command) {
					t.Errorf("command without confirmation: %q", command)
				}
			}
		})
	}
}

var announcedBackup = regexp.MustCompile(`data-\d{4}-\d\d-\d\d-\d{6}-backup\b`)

// externalMongo answers everything between the directory and the confirmation.
var externalMongo = []string{"example.com", "", "", "2", "db.example.net", "", "", "", "1", "alice@example.com", "", "", "", "3"}

func existingExternal(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if out, err := runWizard(t, &fakeRunner{}, nil, append(append([]string{dir}, externalMongo...), "y")...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return dir
}

func TestExistingPlanFailsBeforeAnythingHappens(t *testing.T) {
	dir := existingExternal(t)
	// A database of an unknown origin: a container can't use it without its password.
	if err := os.MkdirAll(filepath.Join(dir, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "users")
	parent, docker := filepath.Dir(dir), &fakeDocker{dir: dir}
	before := snapshot(t, parent)
	// Change the settings: MongoDB in a container.
	out, err := runWizard(t, docker, nil, dir, "2", "", "", "", "1", "", "", "", "", "", "", "", "y")
	if err == nil || !strings.Contains(err.Error(), "already has a database") {
		t.Errorf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "Write the configuration") {
		t.Errorf("asked although it can't work:\n%s", out)
	}
	if after := snapshot(t, parent); after != before {
		t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
	}
	for _, command := range docker.commands {
		if !readOnly.MatchString(command) {
			t.Errorf("command although it can't work: %q", command)
		}
	}
}

func TestExistingExternalMongoIsNotInBackup(t *testing.T) {
	for name, answers := range map[string][]string{
		"restore": {"2", "n"},
		"clean":   append(append([]string{"4"}, externalMongo...), "n"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := existingExternal(t)
			if err := os.Chmod(dir, 0755); err != nil { // something to restore
				t.Fatal(err)
			}
			out, err := runWizard(t, &fakeDocker{dir: dir}, nil, append([]string{dir}, answers...)...)
			if !errors.Is(err, wizard.ErrAborted) {
				t.Errorf("err = %v, want ErrAborted\n%s", err, out)
			}
			if !strings.Contains(out, "external MongoDB server is neither backed up nor cleaned") {
				t.Errorf("not told that the external data is neither backed up nor cleaned:\n%s", out)
			}
		})
	}
}

func TestExistingFailedBackup(t *testing.T) {
	for name, prepare := range map[string]func(*fakeDocker){
		"stop fails":         func(d *fakeDocker) { d.fail = "docker stop" },
		"stop has no effect": func(d *fakeDocker) { d.noStop = true },
		"copy fails":         func(d *fakeDocker) { d.fail = "/source" },
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			prepare(docker)
			before, _ := os.ReadFile(filepath.Join(dir, "compose.yaml"))
			out, err := runWizard(t, docker, nil, dir, "2", "", "", "8443", "", "", "", "", "", "y")
			if err == nil {
				t.Fatalf("no error\n%s", out)
			}
			if after, _ := os.ReadFile(filepath.Join(dir, "compose.yaml")); string(before) != string(after) {
				t.Error("changed without a backup")
			}
			if docker.index("docker start b a") < 0 || docker.index("--force-recreate") >= 0 {
				t.Errorf("the old installation wasn't started again: %q", docker.commands)
			}
			if names := backups(t, dir); len(names) != 0 {
				t.Errorf("left behind: %q", names)
			}
		})
	}
}

func TestExistingFailedMove(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can rename everything")
	}
	dir, docker := existing(t)
	parent := filepath.Dir(dir)
	if err := os.Chmod(parent, 0555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0755)
	out, err := runWizard(t, docker, nil, append([]string{dir, "3"}, firstRun(dir)[1:]...)...)
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Errorf("err = %v\n%s", err, out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "db", "WiredTiger")); string(data) != "users" {
		t.Errorf("the database is %q", data)
	}
	if docker.stopped || docker.startErr != nil || docker.index("docker stop") < 0 || docker.index("--force-recreate") >= 0 || len(backups(t, dir)) != 0 {
		t.Errorf("not as before: %v, %q", docker.startErr, docker.commands)
	}
}

func TestExistingFailedWriteAfterMove(t *testing.T) {
	dir, docker := existing(t)
	defer func(original func(string, []wizard.File) error) { writeFiles = original }(writeFiles)
	writeFiles = func(string, []wizard.File) error { return errors.New("disk full") }
	out, err := runWizard(t, docker, nil, append([]string{dir, "3"}, firstRun(dir)[1:]...)...)
	names := backups(t, dir)
	if len(names) != 1 || err == nil || !strings.Contains(err.Error(), names[0]) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("backups = %q, err = %v\n%s", names, err, out)
	}
	if data, _ := os.ReadFile(filepath.Join(names[0], "db", "WiredTiger")); string(data) != "users" {
		t.Errorf("the database in the backup is %q", data)
	}
	if !docker.stopped || docker.index("docker start") >= 0 {
		t.Errorf("containers were started without their data: %q", docker.commands)
	}
}

func TestExistingCleanNeedsStoppedContainers(t *testing.T) {
	for name, prepare := range map[string]func(*fakeDocker){
		"stop fails":         func(d *fakeDocker) { d.fail = "docker stop" },
		"stop has no effect": func(d *fakeDocker) { d.noStop = true },
		"the list fails afterwards": func(d *fakeDocker) {
			d.hook = func(command string) {
				if strings.HasPrefix(command, "docker stop ") {
					d.fail = "docker ps"
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			prepare(docker)
			before, _ := os.ReadFile(filepath.Join(dir, "gostfixwizard.json"))
			out, err := runWizard(t, docker, nil, append([]string{dir, "3"}, firstRun(dir)[1:]...)...)
			if err == nil {
				t.Errorf("no error\n%s", out)
			}
			after, _ := os.ReadFile(filepath.Join(dir, "gostfixwizard.json"))
			data, _ := os.ReadFile(filepath.Join(dir, "db", "WiredTiger"))
			if string(before) != string(after) || string(data) != "users" || len(backups(t, dir)) != 0 {
				t.Error("moved or written although containers may be running")
			}
			if docker.index("docker start") < 0 || docker.startErr != nil {
				t.Errorf("not started again: %v, %q", docker.startErr, docker.commands)
			}
		})
	}
}

func TestExistingRestoreWithoutAnswers(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"missing": os.Remove,
		"broken":  func(path string) error { return os.WriteFile(path, []byte("{"), 0600) },
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existing(t)
			state := filepath.Join(dir, "gostfixwizard.json")
			if err := damage(state); err != nil {
				t.Fatal(err)
			}
			config := filepath.Join(dir, "config", "main.cf")
			data, _ := os.ReadFile(config)
			writeFile(t, config, string(data)+"# mine\n")
			password, _ := os.ReadFile(filepath.Join(dir, "secrets", "container-dbpassword"))
			docker.hook = func(command string) {
				if data, _ := os.ReadFile(config); strings.Contains(command, "/source") && !strings.Contains(string(data), "# mine") {
					t.Error("written before the backup")
				}
			}
			// Restore, then all questions with recovered defaults: domain, host, port, MongoDB, mailboxes,
			// user, name, password twice, certificate mode, its two files.
			out, err := runWizard(t, docker, nil, dir, "2", "", "", "", "", "", "alice@example.com", "", "new-password", "new-password", "", "", "", "y")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			oneBackup(t, dir, out)
			if data, _ := os.ReadFile(config); strings.Contains(string(data), "# mine") || !strings.Contains(string(data), "myhostname = mail.example.com") {
				t.Errorf("main.cf wasn't written with the recovered answers:\n%s", data)
			}
			if data, _ := os.ReadFile(state); !strings.Contains(string(data), "alice@example.com") {
				t.Errorf("the answers weren't stored: %s", data)
			}
			if after, _ := os.ReadFile(filepath.Join(dir, "secrets", "container-dbpassword")); string(after) != string(password) {
				t.Error("the password of the database was replaced")
			}
			if !slices.Contains(docker.stdin, "new-password\n") {
				t.Errorf("the user wasn't updated: %q", docker.commands)
			}
		})
	}
}

func TestExistingWithoutDocker(t *testing.T) {
	for _, fail := range []string{"docker info", "docker ps"} {
		dir, docker := existing(t)
		docker.fail = fail
		out, err := runWizard(t, docker, nil, dir, "2", "")
		if err != nil {
			t.Errorf("%v\n%s", err, out)
		}
		if docker.stopped || len(backups(t, dir)) != 0 || !strings.Contains(out, "Docker") {
			t.Errorf("%s fails: %q\n%s", fail, docker.commands, out)
		}
	}
}

func TestExistingWithoutStart(t *testing.T) {
	dir, docker := existing(t)
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") {
			stop := docker.index("docker stop")
			listed := stop >= 0 && slices.ContainsFunc(docker.commands[stop:], func(c string) bool { return strings.HasPrefix(c, "docker ps ") })
			if !docker.stopped || !listed {
				t.Errorf("copied without stopping and listing again: %q", docker.commands)
			}
		}
	}
	out, err := runWizard(t, docker, []string{"-no-start"}, dir, "2", "", "", "8443", "", "", "", "", "", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	state, _ := os.ReadFile(filepath.Join(oneBackup(t, dir, out), "gostfixwizard.json"))
	if len(state) == 0 || strings.Contains(string(state), "8443") {
		t.Errorf("the backup doesn't have the previous settings: %s", state)
	}
	if docker.index("/source") < 0 || !docker.stopped || docker.index("docker start") >= 0 {
		t.Errorf("the containers have to be stopped and stay so: %q", docker.commands)
	}
	if docker.index("--force-recreate") >= 0 || !strings.Contains(out, "Start the server with these commands") {
		t.Errorf("%q\n%s", docker.commands, out)
	}
}

func TestExistingAbortedDeployTellsThatTheServerIsStopped(t *testing.T) {
	dir, docker := existing(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	docker.fail = "--force-recreate"
	docker.hook = func(command string) {
		if strings.Contains(command, docker.fail) {
			cancel()
		}
	}
	var out strings.Builder
	in := strings.NewReader(strings.Join([]string{dir, "2", "", "", "8443", "", "", "", "", "", "y"}, "\n") + "\n")
	err := run(ctx, []string{"-accessible", "-source", ".."}, in, &out, docker)
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v, want ErrAborted", err)
	}
	oneBackup(t, dir, out.String())
	if !strings.Contains(out.String(), "mail server was stopped and may not run now") {
		t.Errorf("not told that the server is stopped:\n%s", out.String())
	}
}

func TestExistingRestoreKeepsOtherServices(t *testing.T) {
	dir, docker := existing(t)
	compose := filepath.Join(dir, "compose.yaml")
	data, _ := os.ReadFile(compose)
	changed := strings.Replace(string(data), "services:\n", "services:\n    mine:\n        image: x\n        environment: [\"TZ=UTC\"]\n", 1)
	if changed == string(data) {
		t.Fatal("no services")
	}
	writeFile(t, compose, changed)
	if err := os.Remove(filepath.Join(dir, "config", "master.cf")); err != nil {
		t.Fatal(err)
	}
	if out, err := runWizard(t, docker, nil, dir, "2", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if data, _ := os.ReadFile(compose); string(data) != changed {
		t.Errorf("the additional service is lost:\n%s", data)
	}
}

func TestExistingFailedDeployNamesBackup(t *testing.T) {
	dir, docker := existing(t)
	docker.fail = "--force-recreate"
	out, err := runWizard(t, docker, nil, dir, "2", "", "", "8443", "", "", "", "", "", "y")
	if names := backups(t, dir); err == nil || len(names) != 1 || !strings.Contains(err.Error(), names[0]) {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestExistingCancelledBackupStartsAgain(t *testing.T) {
	dir, docker := existing(t)
	ctx, cancel := context.WithCancel(context.Background())
	docker.fail = "/source"
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") {
			cancel()
		}
	}
	args := []string{"-accessible", "-source", ".."}
	in := strings.NewReader(strings.Join([]string{dir, "2", "", "", "8443", "", "", "", "", "", "y"}, "\n") + "\n")
	if err := run(ctx, args, in, io.Discard, docker); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v, want ErrAborted", err)
	}
	if docker.stopped || docker.startErr != nil || len(backups(t, dir)) != 0 {
		t.Errorf("not as before: %v, %q", docker.startErr, docker.commands)
	}
}

func TestExistingLinkedDirectory(t *testing.T) {
	dir, docker := existing(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	lines := append([]string{link, "3"}, firstRun(dir)[1:]...)
	out, err := runWizard(t, docker, nil, lines...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	oneBackup(t, dir, out)
	if _, err := os.Stat(filepath.Join(link, "compose.yaml")); err != nil {
		t.Errorf("the link is broken: %v", err)
	}
}

func TestExistingFailedWriteStaysStopped(t *testing.T) {
	dir, docker := existing(t)
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") { // the state is written last and can't be replaced
			state := filepath.Join(dir, "gostfixwizard.json")
			_ = os.Remove(state)
			_ = os.MkdirAll(filepath.Join(state, "x"), 0755)
		}
	}
	_, err := runWizard(t, docker, nil, dir, "2", "", "", "8443", "", "", "", "", "", "y")
	if names := backups(t, dir); err == nil || len(names) != 1 || !strings.Contains(err.Error(), names[0]) {
		t.Errorf("the error doesn't name the backup: %v", err)
	}
	if !docker.stopped || docker.index("docker start") >= 0 {
		t.Errorf("started with a half written configuration: %q", docker.commands)
	}
}
