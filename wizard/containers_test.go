package wizard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

type containersScript struct {
	prefix string
	output string
	err    error
}

type containersRunner struct {
	commands []string
	script   []containersScript
}

func (r *containersRunner) Run(_ context.Context, _ io.Reader, out io.Writer, name string, args ...string) error {
	command := strings.Join(append([]string{name}, args...), " ")
	r.commands = append(r.commands, command)
	for _, step := range r.script {
		if strings.HasPrefix(command, step.prefix) {
			if _, err := io.WriteString(out, step.output); err != nil {
				return err
			}
			return step.err
		}
	}
	return nil
}

func TestCheckDocker(t *testing.T) {
	r := &containersRunner{}
	if err := CheckDocker(context.Background(), r); err != nil {
		t.Fatalf("CheckDocker: %v", err)
	}
	if len(r.commands) != 1 || r.commands[0] != "docker info" {
		t.Fatalf("commands = %q", r.commands)
	}
	failure := errors.New("daemon unavailable")
	r = &containersRunner{script: []containersScript{{prefix: "docker info", err: failure}}}
	if err := CheckDocker(context.Background(), r); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("error = %v, want ErrNoDaemon", err)
	}
}

func TestImageExists(t *testing.T) {
	r := &containersRunner{}
	if !ImageExists(context.Background(), r, "mongo:latest") {
		t.Fatal("ImageExists = false")
	}
	if len(r.commands) != 1 || r.commands[0] != "docker image inspect mongo:latest" {
		t.Fatalf("commands = %q", r.commands)
	}
	r.script = []containersScript{{prefix: "docker image inspect", err: errors.New("missing")}}
	if ImageExists(context.Background(), r, "missing") {
		t.Fatal("ImageExists = true")
	}
}

func TestListContainers(t *testing.T) {
	const format = `{{.ID}}|{{.State}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.service"}}|{{.Label "com.docker.compose.oneoff"}}|{{.Label "com.docker.compose.project.working_dir"}}`
	output := "abc|running|gostfix|mongo|False|/srv\n" +
		"def|exited|other|web|true|/data|with|pipes\n" +
		"ghi|paused|other|worker|False|/elsewhere\n" +
		"jkl|restarting|gostfix|worker|False|/srv\n"
	r := &containersRunner{script: []containersScript{{prefix: "docker ps", output: output}}}
	got, err := ListContainers(context.Background(), r, "/data|with|pipes")
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	want := "docker ps -a --no-trunc --filter label=com.docker.compose.project --format " + format
	if len(r.commands) != 1 || r.commands[0] != want {
		t.Fatalf("command = %q, want %q", r.commands, want)
	}
	if len(got) != 3 || got[0].ID != "abc" || !got[0].Running || got[1].ID != "def" ||
		got[1].Running || !got[1].OneOff || got[1].Dir != "/data|with|pipes" || !got[2].Running {
		t.Fatalf("containers = %+v", got)
	}

	r.script = []containersScript{{prefix: "docker ps", output: "bad line\n"}}
	if _, err := ListContainers(context.Background(), r, "/data"); err == nil ||
		!strings.Contains(err.Error(), "bad line") {
		t.Fatalf("malformed line error = %v", err)
	}
	failure := errors.New("docker failed")
	r.script = []containersScript{{prefix: "docker ps", err: failure}}
	if _, err := ListContainers(context.Background(), r, "/data"); !errors.Is(err, failure) {
		t.Fatalf("command error = %v", err)
	}
}

func TestStopContainers(t *testing.T) {
	containers := []Container{
		{ID: "abc", Service: "mongo", Running: true},
		{ID: "def", Service: "web"},
	}
	r := &containersRunner{script: []containersScript{
		{prefix: "docker stop", output: "stopped\n"},
		{prefix: "docker ps", output: "abc|exited|gostfix|mongo|False|/srv\n"},
	}}
	var out bytes.Buffer
	if err := StopContainers(context.Background(), r, &out, "/srv", containers); err != nil {
		t.Fatalf("StopContainers: %v", err)
	}
	if len(r.commands) != 2 || r.commands[0] != "docker stop -t 60 abc" {
		t.Fatalf("commands = %q", r.commands)
	}
	if out.String() != "stopped\n" {
		t.Fatalf("output = %q", out.String())
	}

	r = &containersRunner{script: []containersScript{{prefix: "docker ps", output: "abc|running|gostfix|mongo|False|/srv\n"}}}
	if err := StopContainers(context.Background(), r, io.Discard, "/srv", containers); err == nil ||
		!strings.Contains(err.Error(), "mongo") {
		t.Fatalf("remaining container error = %v", err)
	}

	failure := errors.New("no answer")
	for _, command := range []string{"docker stop", "docker ps"} {
		r = &containersRunner{script: []containersScript{{prefix: command, err: failure}}}
		if err := StopContainers(context.Background(), r, io.Discard, "/srv", containers); !errors.Is(err, failure) {
			t.Errorf("%s failed, but the error is %v", command, err)
		}
	}

	r = &containersRunner{}
	if err := StopContainers(context.Background(), r, io.Discard, "/srv", nil); err != nil {
		t.Fatalf("StopContainers without containers: %v", err)
	}
	if len(r.commands) != 1 || !strings.HasPrefix(r.commands[0], "docker ps") {
		t.Fatalf("commands = %q", r.commands)
	}
}

func TestStartContainers(t *testing.T) {
	containers := []Container{
		{ID: "web", Service: "web", Running: true},
		{ID: "one", Service: "mongo", Running: true, OneOff: true},
		{ID: "mongo", Service: "mongo", Running: true},
		{ID: "stopped", Service: "worker"},
	}
	r := &containersRunner{}
	var out bytes.Buffer
	if err := StartContainers(context.Background(), r, &out, containers); err != nil {
		t.Fatalf("StartContainers: %v", err)
	}
	if len(r.commands) != 1 || r.commands[0] != "docker start mongo web" {
		t.Fatalf("commands = %q", r.commands)
	}

	r = &containersRunner{}
	if err := StartContainers(context.Background(), r, io.Discard, []Container{{ID: "one", Running: true, OneOff: true}, {ID: "two"}}); err != nil {
		t.Fatalf("StartContainers with one-off: %v", err)
	}
	if len(r.commands) != 0 {
		t.Fatalf("commands = %q, want none", r.commands)
	}
}

func TestRunningOneOffContainers(t *testing.T) {
	list := "one|running|gostfix|gostfix|True|/srv\n"
	r := &containersRunner{script: []containersScript{{prefix: "docker ps", output: list}}}
	containers, err := ListContainers(context.Background(), r, "/srv")
	if err != nil || len(containers) != 1 || !containers[0].Running || !containers[0].OneOff {
		t.Fatalf("containers = %+v, %v", containers, err)
	}
	if err := StopContainers(context.Background(), r, io.Discard, "/srv", containers); err == nil {
		t.Error("a one-off container still runs, but that isn't an error")
	}
	if !slices.Contains(r.commands, "docker stop -t 60 one") {
		t.Errorf("commands = %q", r.commands)
	}
}
