package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gostfix/wizard"
)

// installExternal installs into dir, whose external database the wizard doesn't know.
func installExternal(t *testing.T, docker *fakeDocker, last ...string) (string, error) {
	t.Helper()
	docker.stopped, docker.removed = true, true
	return runWizard(t, docker, nil, append(append([]string{docker.dir}, externalMongo...), last...)...)
}

// offered fails if the menu doesn't have the choice.
func offered(t *testing.T, docker *fakeDocker, dir, label string) {
	t.Helper()
	if choice(t, docker, dir, label) == "" {
		t.Errorf("the menu lacks %q", label)
	}
}

func isConnected(t *testing.T, dir string) bool {
	t.Helper()
	o, err := wizard.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	return o.Connected
}

// The database of a new installation may be one of an older gostfix.
func TestNewInstallationConvertsDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	docker := &fakeDocker{dir: dir}
	out, err := installExternal(t, docker, "y", "n")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("%v\n%s", err, out)
	}
	contains(t, out, "I backed up this database", "db.example.net", "Stop every other gostfix", "empty database needs none")
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err == nil || docker.index("migrate") >= 0 {
		t.Errorf("changed without a backup: %q", docker.commands)
	}

	docker.broken = func(command string) bool { return strings.Contains(command, "manage migrate") }
	if out, err := installExternal(t, docker, "y", "y"); err == nil || docker.index("--force-recreate") >= 0 {
		t.Fatalf("%v, %q\n%s", err, docker.commands, out)
	}
	if !isConnected(t, dir) {
		t.Error("the next run wouldn't know that the database isn't converted")
	}

	// The build in the state is the present one already. Users exist, contrary to the first answer.
	docker.broken, docker.commands = nil, nil
	const kept = "Don't overwrite a backup that you made before that run"
	repeat := []string{dir, "3", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "y", "", "", "", "y", "y"}
	if strings.Contains(out, kept) {
		t.Errorf("there was no run before:\n%s", out)
	}
	if out, err = runWizard(t, docker, nil, repeat...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, kept)
	inOrder(t, docker, "manage migrate", "--force-recreate")
	if docker.index("user add") >= 0 {
		t.Errorf("the user exists: %q", docker.commands)
	}
	if isConnected(t, dir) {
		t.Error("the format is known now")
	}

	docker.commands = nil
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("2", "db.example.net", false, "y")...)...); err != nil || strings.Contains(out, "I backed up") {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.index("--force-recreate") < 0 || docker.index("migrate") >= 0 {
		t.Errorf("commands = %q", docker.commands)
	}
}

func TestOtherDatabaseIsConverted(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	docker.hook = func(command string) {
		if strings.Contains(command, "manage migrate") && !isConnected(t, dir) {
			t.Error("an interruption now would leave the database half converted")
		}
	}
	if isConnected(t, dir) {
		t.Fatal("connected already")
	}
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("2", "db2.example.net", true, "y")...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker stop", "/source", "manage migrate", "--force-recreate")
	if isConnected(t, dir) {
		t.Error("the format is known now")
	}
}

// A clean installation can get the database that the old server uses.
func TestCleanAsksAfterTheStop(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	before := snapshot(t, filepath.Dir(dir))
	clean := append([]string{dir, choice(t, docker, dir, "Create a new clean")}, externalMongo...)
	docker.commands = nil
	out, err := runWizard(t, docker, nil, append(clean, "y", "n")...)
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("%v\n%s", err, out)
	}
	startedAgain(t, docker, imageID(installedBuild))
	if after := snapshot(t, filepath.Dir(dir)); after != before {
		t.Errorf("changed, before:\n%s\nafter:\n%s", before, after)
	}
}

// While the wizard waits for the backup the server is down, so it has to start
// again if the terminal is gone.
func TestCancelledBackupQuestionStartsAgain(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	ctx, cancel := context.WithCancel(context.Background())
	docker.hook = func(command string) {
		if strings.HasPrefix(command, "docker stop") {
			cancel()
		}
	}
	in := strings.NewReader(strings.Join([]string{dir, "2", "y", "y"}, "\n") + "\n")
	if err := run(ctx, []string{"-accessible", "-source", ".."}, in, io.Discard, docker); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v", err)
	}
	startedAgain(t, docker, imageID(installedBuild))
	if docker.startErr != nil || len(backups(t, dir)) != 0 {
		t.Errorf("%v, backups = %q", docker.startErr, backups(t, dir))
	}
}

func TestLostTerminalInterrupts(t *testing.T) {
	ctx, stop := interruptible()
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Error("the wizard doesn't notice it")
	}
}

// If the old server doesn't start again after "no", the user has to know it.
func TestNoBackupAndNoStart(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir, broken: func(command string) bool { return strings.HasPrefix(command, "docker start") }}
	source(t, format2)
	out, err := runWizard(t, docker, nil, dir, "2", "y", "n")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v", err)
	}
	contains(t, out, "the mail server is stopped, it can't be started again")
}

func setStopped(t *testing.T, dir string, stopped time.Time) {
	t.Helper()
	o, err := wizard.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []*wizard.Recovery{o.Attempt, o.Previous} {
		if r != nil {
			r.Stopped = stopped
		}
	}
	if err := wizard.SaveState(dir, o); err != nil {
		t.Fatal(err)
	}
}

// The name of the backup has the time before the image was built. The database of
// that time doesn't fit to the files.
func TestGoBackNamesTheTimeOfTheStop(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const stopped = "2031-02-03 04:05:06"
	at, err := time.ParseInLocation(time.DateTime, stopped, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	setStopped(t, dir, at)
	out, err := goBack(t, docker, dir, "n")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("%v\n%s", err, out)
	}
	contains(t, out, "The external database on db.example.net has to go back to its state of "+stopped, "passwords and certificates of "+stopped)
	if strings.Contains(out, backupDate(stateOf(t, dir).Previous.Backup)) {
		t.Errorf("two times for one backup\n%s", out)
	}
	goBackWithoutDatabase(t, docker, dir)

	mountPoint = func(string) bool { return true }
	t.Cleanup(func() { mountPoint = wizard.MountPoint })
	if out, err = goBack(t, docker, dir); err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "Restore the external database on db.example.net to its state of "+stopped)

	// An older wizard didn't store it.
	setStopped(t, dir, time.Time{})
	_, err = goBack(t, docker, dir)
	contains(t, err.Error(), "to its state of "+backupDate(stateOf(t, dir).Previous.Backup))
}

// The second backup would be of a database that is converted in part.
func TestRepeatedUpdateKeepsTheFirstBackup(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	docker.broken = func(command string) bool { return strings.Contains(command, "manage migrate") }
	// Go back, but the database isn't restored: the reason of the failure has to be told.
	out, err := runWizard(t, docker, nil, dir, "2", "y", "y", "y", "n")
	if err == nil || errors.Is(err, wizard.ErrAborted) || strings.Contains(out, "Don't overwrite") {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, err.Error(), "command failed", "was stopped")
	contains(t, out, "I restored the database", "is only a copy of the backup", `"no" leaves the mail server stopped`)
	if !docker.stopped || docker.index("docker start") >= 0 || docker.index("--force-recreate") >= 0 {
		t.Errorf("something runs on a database that is converted in part: %q", docker.commands)
	}
	attempt := stateOf(t, dir).Attempt
	if attempt == nil {
		t.Fatal("no way back")
	}

	docker.broken = nil
	out, err = runWizard(t, docker, nil, dir, choice(t, docker, dir, "Restore what is missing"), "y", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "Don't overwrite a backup of "+stoppedAt(*attempt))
	if p := stateOf(t, dir).Previous; p == nil || p.Backup != attempt.Backup || !p.Stopped.Equal(attempt.Stopped) {
		t.Errorf("Previous = %+v, want %+v", p, attempt)
	}
}

// Once the database is restored the present server can't use it anymore.
func TestNothingStartsOnARestoredDatabase(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	docker.commands = nil
	swapData = func(string, string) error { return errors.New("can't exchange them") }
	t.Cleanup(func() { swapData = wizard.SwapData })
	out, err := goBack(t, docker, dir, "y", "y")
	if err == nil || strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, err.Error(), "The database is restored already", "stays stopped")
	if !docker.stopped || docker.index("docker start") >= 0 {
		t.Errorf("commands = %q", docker.commands)
	}
	swapData = wizard.SwapData
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil || docker.runs != imageID(installedBuild) {
		t.Errorf("it can't be repeated: %v, runs %s\n%s", err, docker.runs, out)
	}
}

// The user may be restoring the database at that moment: a server that starts would
// store mail in it that gets lost.
func TestInterruptedRestoreStartsNothing(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	if out, err := runWizard(t, docker, nil, dir, "2", "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	back := choice(t, docker, dir, "Go back to")
	docker.commands = nil
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in, answers := io.Pipe()
	defer answers.Close()
	out := &cancelAt{text: "I restored the database to its state of", cancel: cancel}
	go func() { _, _ = io.WriteString(answers, dir+"\n"+back+"\ny\n") }()
	if err := run(ctx, []string{"-accessible", "-source", ".."}, in, out, docker); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v", err)
	}
	inOrder(t, docker, "docker stop", "/source")
	if !docker.stopped || docker.index("docker start") >= 0 || docker.index("--force-recreate") >= 0 {
		t.Errorf("something runs: %q", docker.commands)
	}
	contains(t, out.String(), "restored already, or in part", "go back again")
	if strings.Contains(out.String(), "\naborted\n") {
		t.Errorf("tells it twice\n%s", out)
	}

	// Nobody may have seen the message, if the terminal is gone.
	menu, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatalf("%v\n%s", err, menu)
	}
	contains(t, menu, "Going back was interrupted", "Go back to", "Create a new clean")
	for _, wrong := range []string{"Change the settings", "Restore what is missing", "Update gostfix"} {
		if strings.Contains(menu, wrong) {
			t.Errorf("offers %q, which uses the restored database with the present files", wrong)
		}
	}
	// Whoever says that the database is the present one gets the whole menu again.
	if out, err := goBack(t, docker, dir, "y", "n"); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("%v\n%s", err, out)
	}
	offered(t, docker, dir, "Change the settings")
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil || docker.runs != imageID(installedBuild) {
		t.Errorf("it can't be repeated: %v, runs %s\n%s", err, docker.runs, out)
	}
	if o, err := wizard.LoadState(dir); err != nil || o.Restoring {
		t.Errorf("Restoring = %v, %v", o.Restoring, err)
	}
}

// cancelAt is the output of the wizard, and cancels once it has text.
type cancelAt struct {
	lock   sync.Mutex // the prompt writes in a goroutine of its own
	b      strings.Builder
	text   string
	cancel func()
}

func (c *cancelAt) Write(p []byte) (int, error) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.b.Write(p)
	if strings.Contains(c.b.String(), c.text) {
		c.cancel()
	}
	return len(p), nil
}

func (c *cancelAt) String() string {
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.b.String()
}

// The warning is about the database that the failed run used, not about the other one.
func TestFailedChangeWarnsAboutTheRightDatabase(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	docker.broken = func(command string) bool { return strings.Contains(command, "manage migrate") }
	if out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost("2", "db2.example.net", true, "y", "n")...)...); err == nil || strings.Contains(out, "Don't overwrite") {
		t.Fatalf("%v\n%s", err, out)
	}
	change := choice(t, docker, dir, "Change the settings")
	for host, warned := range map[string]bool{"db2.example.net": true, "db.example.net": false} {
		// The backup isn't made, so nothing changes. The user is asked about again, because none was created.
		out, err := runWizard(t, docker, nil, append([]string{dir}, externalHost(change, host, true, "y")[:22]...)...)
		if !errors.Is(err, wizard.ErrAborted) {
			t.Errorf("%s: %v\n%s", host, err, out)
		}
		contains(t, out, "I backed up this database")
		if strings.Contains(out, "Don't overwrite") != warned {
			t.Errorf("%s: warned %v, want %v\n%s", host, !warned, warned, out)
		}
	}
}

// After "-no-start" the user starts the server by hand. It refuses a database of
// another format, so nothing is unknown once it runs.
func TestRunningServerKnowsItsDatabase(t *testing.T) {
	// One that refuses the database runs for moments: it is started again and again.
	for name, runs := range map[string]bool{"healthy": true, "stopped": false, "starting": false, "unhealthy": false, "unknown": false} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			answers := append(append([]string{dir}, externalMongo...), "y", "y")
			if out, err := runWizard(t, &fakeDocker{dir: dir, stopped: true, removed: true}, []string{"-no-start"}, answers...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !isConnected(t, dir) {
				t.Fatal("nothing has used the database yet")
			}
			docker := &fakeDocker{dir: dir, stopped: name == "stopped", health: name}
			source(t, buildB) // the same format
			out, err := runWizard(t, docker, nil, dir, "2", "new-password", "new-password", "y", "y")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if asked := strings.Contains(out, "I backed up this database"); asked == runs || docker.index("migrate") >= 0 == runs {
				t.Errorf("asked %v, commands = %q", asked, docker.commands)
			}
			// The backup has the mark of -no-start, but its server works again.
			if out, err := goBack(t, docker, dir, "y", "y"); err != nil || isConnected(t, dir) {
				t.Errorf("still unknown after going back: %v\n%s", err, out)
			}
		})
	}
}

// Starting the new version, which the last message offers otherwise, would use the
// restored database with the present files.
func TestInterruptedRestoreAfterFailedUpdate(t *testing.T) {
	dir := existingExternal(t)
	docker := &fakeDocker{dir: dir}
	source(t, format2)
	docker.broken = func(command string) bool { return strings.Contains(command, "manage migrate") }
	in, answers := io.Pipe()
	go func() {
		_, _ = io.WriteString(answers, strings.Join([]string{dir, "2", "y", "y", "y"}, "\n")+"\n")
		_ = answers.Close() // the question for the restored database gets no answer
	}()
	var out strings.Builder
	err := run(context.Background(), []string{"-accessible", "-source", ".."}, in, &out, docker)
	if err == nil {
		t.Fatalf("no error\n%s", out.String())
	}
	contains(t, out.String(), "restored already, or in part")
	contains(t, err.Error(), "command failed", "Only going back fits to the restored database", firstBackup(t, dir))
	if strings.Contains(err.Error(), "to start it") || !docker.stopped {
		t.Errorf("stopped %v, %v", docker.stopped, err)
	}
}

// Without the backup there is no way back, so the user restores the database of the
// present version. Once it works the interrupted restore doesn't count anymore.
func TestInterruptedRestoreWithoutBackup(t *testing.T) {
	dir, docker := updated(t)
	if err := errors.Join(setRestoring(dir, true), os.RemoveAll(stateOf(t, dir).Previous.Backup)); err != nil {
		t.Fatal(err)
	}
	source(t, buildC)
	out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix"), "y")
	if err != nil || strings.Contains(out, "Going back was interrupted") {
		t.Fatalf("%v\n%s", err, out)
	}
	offered(t, docker, dir, "Go back to")
	offered(t, docker, dir, "Change the settings")

	// The backup of that update has the mark, too.
	if err := setRestoring(stateOf(t, dir).Previous.Backup, true); err != nil {
		t.Fatal(err)
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if o, err := wizard.LoadState(dir); err != nil || o.Restoring {
		t.Errorf("Restoring = %v, %v", o.Restoring, err)
	}
}

func TestFailedUpdateAfterInterruptedRestore(t *testing.T) {
	dir, docker := updated(t)
	if err := errors.Join(setRestoring(dir, true), os.RemoveAll(stateOf(t, dir).Previous.Backup)); err != nil {
		t.Fatal(err)
	}
	source(t, buildC)
	docker.breaks(buildC)
	if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix"), "y", "n"); err == nil {
		t.Fatalf("no error\n%s", out)
	}
	offered(t, docker, dir, "Restore what is missing")
}

// The update of MongoDB is offered during an interrupted restore, too.
func TestMongoUpdateEndsInterruptedRestore(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.0", "8.0")
	if err := setRestoring(dir, true); err != nil {
		t.Fatal(err)
	}
	if out, err := updateMongoDB(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	offered(t, docker, dir, "Go back to")
	offered(t, docker, dir, "Change the settings")
}
