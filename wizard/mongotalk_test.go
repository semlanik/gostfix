package wizard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type talkRunner struct {
	answer   string
	err      error
	commands [][]string
}

// The password must not be in a command, everybody on the host could read it.
var talkOptions = Options{DataDir: "/data/mail server", Mongo: MongoOptions{Mode: MongoContainer, User: "secret-user", Password: "secret-password"}}

func (r *talkRunner) Run(_ context.Context, _ io.Reader, out io.Writer, name string, args ...string) error {
	r.commands = append(r.commands, append([]string{name}, args...))
	_, _ = io.WriteString(out, r.answer)
	return r.err
}

func TestMongoStatusSeries(t *testing.T) {
	tests := []struct {
		version string
		want    string
	}{
		{version: "8.3.18", want: "8.3"},
		{version: "9.0.9-rc1", want: "9.0"},
		{version: "8", want: ""},
		{version: "", want: ""},
		{version: "x.y.z", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			status := MongoStatus{Version: tt.version}
			if got := status.Series(); got != tt.want {
				t.Fatalf("Series() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadMongo(t *testing.T) {
	compose := []string{"docker", "compose"}
	o := talkOptions
	r := &talkRunner{answer: "Warning: something\r\n  gostfix-mongo:{\"version\":\"8.3.18\",\"fcv\":\"8.0\",\"counts\":{\"users\":2,\"mbab\":15}}\r\nbye\n"}

	got, err := ReadMongo(context.Background(), r, compose, o)
	if err != nil {
		t.Fatalf("ReadMongo() error = %v", err)
	}
	want := MongoStatus{
		Version: "8.3.18",
		FCV:     "8.0",
		Counts:  map[string]int{"users": 2, "mbab": 15},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadMongo() = %#v, want %#v", got, want)
	}
	if len(r.commands) != 1 {
		t.Fatalf("got %d commands, want 1", len(r.commands))
	}

	command := r.commands[0]
	prefix := []string{
		"docker", "compose", "--project-directory", "/data/mail server",
		"exec", "-T", "mongo", "mongosh", "--quiet", "--norc",
		"--host", "127.0.0.1", "--eval",
	}
	if len(command) != len(prefix)+1 {
		t.Fatalf("command = %q, want prefix followed by one script", command)
	}
	if !slices.Equal(command[:len(prefix)], prefix) {
		t.Fatalf("command prefix = %q, want %q", command[:len(prefix)], prefix)
	}
	script := command[len(command)-1]
	for _, text := range []string{"readFileSync", "/run/secrets/", "dbuser", "dbpassword", "gostfix-mongo:"} {
		if !strings.Contains(script, text) {
			t.Errorf("script does not contain %q: %s", text, script)
		}
	}
	if strings.Contains(strings.Join(command, " "), "secret-") {
		t.Errorf("the command contains a secret: %q", command)
	}
}

func TestReadMongoErrors(t *testing.T) {
	runnerErr := errors.New("runner failed")
	tests := []struct {
		name       string
		answer     string
		err        error
		wantOutput string
		wantIs     error
	}{
		{name: "command", answer: "  runner output \r\n", err: runnerErr, wantOutput: "runner output", wantIs: runnerErr},
		{name: "no marker", answer: "  no marker here \r\n", wantOutput: "no marker here"},
		{name: "invalid JSON", answer: "gostfix-mongo:{not json}\n"},
		{name: "empty version", answer: `gostfix-mongo:{"version":"","fcv":"8.0","counts":{"users":2}}`},
		{name: "empty FCV", answer: `gostfix-mongo:{"version":"8.3.18","fcv":"","counts":{"users":2}}`},
		{name: "nil counts", answer: `gostfix-mongo:{"version":"8.3.18","fcv":"8.0","counts":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &talkRunner{answer: tt.answer, err: tt.err}
			_, err := ReadMongo(context.Background(), r, []string{"docker", "compose"}, Options{DataDir: "/data/mail server"})
			if err == nil {
				t.Fatal("ReadMongo() error = nil, want an error")
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("error %v does not wrap %v", err, tt.wantIs)
			}
			if tt.wantOutput != "" && !strings.Contains(err.Error(), tt.wantOutput) {
				t.Errorf("error %q does not contain output %q", err, tt.wantOutput)
			}
		})
	}
}

func TestRaiseMongo(t *testing.T) {
	compose := []string{"docker", "compose"}
	o := talkOptions

	t.Run("success", func(t *testing.T) {
		r := &talkRunner{}
		var out bytes.Buffer
		if err := RaiseMongo(context.Background(), r, compose, o, "9.0", &out); err != nil {
			t.Fatalf("RaiseMongo() error = %v", err)
		}
		if len(r.commands) != 1 {
			t.Fatalf("got %d commands, want 1", len(r.commands))
		}
		command := r.commands[0]
		prefix := []string{
			"docker", "compose", "--project-directory", "/data/mail server",
			"exec", "-T", "mongo", "mongosh", "--quiet", "--norc",
			"--host", "127.0.0.1", "--eval",
		}
		if len(command) != len(prefix)+1 {
			t.Fatalf("command = %q, want prefix followed by one script", command)
		}
		if !slices.Equal(command[:len(prefix)], prefix) {
			t.Fatalf("command prefix = %q, want %q", command[:len(prefix)], prefix)
		}
		script := command[len(command)-1]
		if strings.Contains(strings.Join(command, " "), "secret-") {
			t.Errorf("the command contains a secret: %q", command)
		}
		for _, text := range []string{"readFileSync", "/run/secrets/", "dbuser", "dbpassword", "setFeatureCompatibilityVersion", "9.0", "confirm"} {
			if !strings.Contains(script, text) {
				t.Errorf("script does not contain %q: %s", text, script)
			}
		}
		if !strings.Contains(out.String(), "Raise the compatibility version of the database to 9.0") {
			t.Errorf("output %q does not contain the title", out.String())
		}
	})

	t.Run("wrapped error", func(t *testing.T) {
		runnerErr := errors.New("raise failed")
		r := &talkRunner{err: runnerErr}
		var out bytes.Buffer
		err := RaiseMongo(context.Background(), r, compose, o, "9.0", &out)
		if !errors.Is(err, runnerErr) {
			t.Fatalf("RaiseMongo() error = %v, want wrapped %v", err, runnerErr)
		}
	})
}

func TestRaiseMongoSeries(t *testing.T) {
	for _, series := range []string{"", "9", "9.0.1", "9.0'})", "x"} {
		t.Run(strconv.Quote(series), func(t *testing.T) {
			r := &talkRunner{}
			var out bytes.Buffer
			err := RaiseMongo(context.Background(), r, []string{"docker", "compose"}, Options{DataDir: "/data/mail server"}, series, &out)
			if err == nil {
				t.Fatal("RaiseMongo() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), strconv.Quote(series)) {
				t.Errorf("error %q does not quote series %q", err, series)
			}
			if len(r.commands) != 0 {
				t.Fatalf("got %d commands, want none", len(r.commands))
			}
		})
	}
}

func TestPullMongo(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		r := &talkRunner{}
		var out bytes.Buffer
		if err := PullMongo(context.Background(), r, "8.3.18", &out); err != nil {
			t.Fatalf("PullMongo() error = %v", err)
		}
		want := []string{"docker", "pull", "mongo:8.3.18"}
		if len(r.commands) != 1 || !slices.Equal(r.commands[0], want) {
			t.Fatalf("commands = %q, want %q", r.commands, want)
		}
		if !strings.Contains(out.String(), "Download MongoDB 8.3.18") {
			t.Errorf("output %q does not contain the title", out.String())
		}
	})

	t.Run("wrapped error", func(t *testing.T) {
		runnerErr := errors.New("pull failed")
		r := &talkRunner{err: runnerErr}
		var out bytes.Buffer
		err := PullMongo(context.Background(), r, "8.3.18", &out)
		if !errors.Is(err, runnerErr) {
			t.Fatalf("PullMongo() error = %v, want wrapped %v", err, runnerErr)
		}
	})
}

func TestStartMongo(t *testing.T) {
	compose := []string{"docker", "compose"}
	o := talkOptions

	t.Run("success", func(t *testing.T) {
		r := &talkRunner{}
		var out bytes.Buffer
		if err := StartMongo(context.Background(), r, compose, o, &out); err != nil {
			t.Fatalf("StartMongo() error = %v", err)
		}
		want := []string{"docker", "compose", "--project-directory", "/data/mail server", "up", "-d", "--wait", "mongo"}
		if len(r.commands) != 1 || !slices.Equal(r.commands[0], want) {
			t.Fatalf("commands = %q, want %q", r.commands, want)
		}
		if !strings.Contains(out.String(), "Start MongoDB") {
			t.Errorf("output %q does not contain the title", out.String())
		}
	})

	t.Run("wrapped error", func(t *testing.T) {
		runnerErr := errors.New("start failed")
		r := &talkRunner{err: runnerErr}
		var out bytes.Buffer
		err := StartMongo(context.Background(), r, compose, o, &out)
		if !errors.Is(err, runnerErr) {
			t.Fatalf("StartMongo() error = %v, want wrapped %v", err, runnerErr)
		}
	})
}
