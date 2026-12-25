package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gostfix/wizard"
)

type fakeRunner struct {
	commands []string
	stdin    []string
	fail     string
}

func (f *fakeRunner) Run(_ context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	command := strings.Join(append([]string{name}, args...), " ")
	f.commands = append(f.commands, command)
	if stdin != nil {
		data, _ := io.ReadAll(stdin)
		f.stdin = append(f.stdin, string(data))
	}
	if f.fail != "" && strings.Contains(command, f.fail) {
		return errors.New("command failed")
	}
	switch {
	case strings.Contains(command, "--is-shallow-repository"):
		_, _ = io.WriteString(out, "false\n")
	case strings.HasPrefix(command, "git ") && strings.Contains(command, " rev-parse "):
		_, _ = io.WriteString(out, installedBuild.Revision+"\n")
	case strings.HasPrefix(command, "git "): // no uncommitted changes
	case versionQuestion.MatchString(command):
		answerVersion(out, installedBuild)
	case strings.HasSuffix(command, " config --format json"):
		answerConfig(out, "gostfix:local", "")
	default:
		_, _ = io.WriteString(out, "2.40.0\n")
	}
	return nil
}

// versionQuestion is the command that asks the program in an image.
var versionQuestion = regexp.MustCompile(`^docker run --rm --pull never --network none --entrypoint /gostfix/bin/gostfix \S+ -version -json$`)

func answerVersion(out io.Writer, b wizard.Build) {
	_ = json.NewEncoder(out).Encode(b)
}

func answerConfig(out io.Writer, image, mongo string) {
	_, _ = fmt.Fprintf(out, "{\n  \"services\": {\n    \"gostfix\": {\n      \"image\": %q\n    },\n    \"mongo\": {\n      \"image\": %q\n    }\n  }\n}\n", image, mongo)
}

func runWizard(t *testing.T, runner wizard.Runner, flags []string, lines ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	args := append([]string{"-accessible", "-source", ".."}, flags...)
	err := run(context.Background(), args, strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, runner)
	return out.String(), err
}

// Directory, server, MongoDB container, single mailbox, delivery, encryption, user with a generated
// password, self-signed certificate, confirmation.
func firstRun(dir string) []string {
	return []string{dir, "example.com", "", "1", "", "", "", "1", "", "1", "", "", "alice@example.com", "", "", "", "3", "y"}
}

var generatedPassword = regexp.MustCompile(`Generated password of alice@example.com[^:]*: (\S+)`)

func TestWizardDeploysAndRunsAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my data")
	runner := &fakeRunner{}
	out, err := runWizard(t, runner, nil, firstRun(dir)...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "unchanged") {
		t.Errorf("a new user is described as an existing one:\n%s", out)
	}
	if want := "docker compose --project-directory '" + dir + "' logs -f"; !strings.Contains(out, want) {
		t.Errorf("the output misses %q:\n%s", want, out)
	}
	match := generatedPassword.FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("the generated password is not shown:\n%s", out)
	}
	if len(runner.stdin) != 1 || runner.stdin[0] != match[1]+"\n" {
		t.Errorf("stdin = %q, want the shown password %q", runner.stdin, match[1])
	}
	if strings.Contains(strings.Join(runner.commands, "\n"), match[1]) {
		t.Error("the password is visible in the arguments of a command")
	}
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(match[1])) {
			t.Errorf("%s contains the password", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	secret := filepath.Join(dir, "secrets", "container-dbpassword")
	before, err := os.ReadFile(secret)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "users")
	again := &fakeDocker{dir: dir}
	out, err = runWizard(t, again, nil, dir, "2", "", "", "", "8443", "", "", "", "", "", "", "", "", "", "y")
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "alice@example.com (exists, unchanged)") {
		t.Errorf("the existing user isn't mentioned:\n%s", out)
	}
	after, _ := os.ReadFile(secret)
	if !bytes.Equal(before, after) {
		t.Error("the second run replaced the MongoDB password")
	}
	if strings.Contains(strings.Join(again.commands, "\n"), "user add") || generatedPassword.MatchString(out) {
		t.Error("the second run touched the existing user")
	}
	compose, _ := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	if !bytes.Contains(compose, []byte("8443:65200")) {
		t.Error("the second run didn't apply the new port")
	}
}

func TestWizardWithoutDocker(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	out, err := runWizard(t, &fakeRunner{fail: "docker"}, nil, firstRun(dir)...)
	if !errors.Is(err, wizard.ErrNoCompose) {
		t.Errorf("err = %v, want ErrNoCompose", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Errorf("the configuration wasn't written: %v", err)
	}
	if !strings.Contains(out, "docker build") || !generatedPassword.MatchString(out) {
		t.Errorf("no instructions:\n%s", out)
	}

	runner := &fakeRunner{}
	if _, err := runWizard(t, runner, []string{"-no-start"}, firstRun(filepath.Join(t.TempDir(), "data"))...); err != nil {
		t.Error(err)
	}
	if strings.Contains(strings.Join(runner.commands, "\n"), "build") {
		t.Error("-no-start started the deployment")
	}
}

func TestWizardWithoutDaemon(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	out, err := runWizard(t, &fakeRunner{fail: "docker info"}, nil, firstRun(dir)...)
	if !errors.Is(err, wizard.ErrNoDaemon) {
		t.Errorf("err = %v, want ErrNoDaemon", err)
	}
	if !strings.Contains(out, "docker compose --project-directory "+dir) {
		t.Errorf("no instructions:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Errorf("the configuration wasn't written: %v", err)
	}
}

func TestWizardAsksBeforeUsingForeignDirectory(t *testing.T) {
	dir := t.TempDir()
	foreign := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(foreign, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{}
	if _, err := runWizard(t, runner, nil, dir, "n"); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v, want ErrAborted", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || len(runner.commands) != 0 {
		t.Errorf("refused, but changed: %v, %q", entries, runner.commands)
	}

	lines := append([]string{dir, "y"}, firstRun(dir)[1:]...)
	if out, err := runWizard(t, runner, nil, lines...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if data, _ := os.ReadFile(foreign); string(data) != "mine" {
		t.Errorf("the foreign file was changed: %q", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Error(err)
	}
}

func TestWizardFailedDeployCanBeRepeated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if _, err := runWizard(t, &fakeRunner{fail: "--force-recreate"}, nil, firstRun(dir)...); err == nil {
		t.Fatal("a failed step must be an error")
	}
	// The user may exist already: its password is asked again and applied.
	runner := &fakeDocker{dir: dir}
	out, err := runWizard(t, runner, nil, dir, "2", "new-password", "new-password", "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(runner.stdin) != 1 || runner.stdin[0] != "new-password\n" || !strings.Contains(strings.Join(runner.commands, "\n"), "-update-existing") {
		t.Errorf("commands = %q, stdin = %q", runner.commands, runner.stdin)
	}
}

func TestWizardWritesNothingWithoutConfirmation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	lines := firstRun(dir)
	lines[len(lines)-1] = "n"
	if _, err := runWizard(t, &fakeRunner{}, nil, lines...); !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v, want ErrAborted", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the data directory was created: %v", err)
	}
}

func TestFindSource(t *testing.T) {
	if dir, err := findSource(""); err != nil || !isSource(dir) {
		t.Errorf("findSource = %q, %v", dir, err)
	}
	if _, err := findSource(t.TempDir()); err == nil {
		t.Error("an unrelated directory was accepted")
	}
}

// The library for the forms panics in this case.
func TestWizardInputEndsAfterWrongChoice(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	out, err := runWizard(t, &fakeRunner{}, nil, dir, "example.com", "", "7")
	if !errors.Is(err, wizard.ErrAborted) {
		t.Errorf("err = %v, want ErrAborted\n%s", err, out)
	}
}
