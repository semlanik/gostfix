package wizard

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

type programRunner struct {
	output      string
	err         error
	command     []string
	deadline    time.Time
	hasDeadline bool
}

func (r *programRunner) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	r.command = append([]string{name}, args...)
	r.deadline, r.hasDeadline = ctx.Deadline()
	_, _ = io.WriteString(out, r.output)
	return r.err
}

func TestProgramBuildCommand(t *testing.T) {
	r := &programRunner{output: "{\"version\":\"0.1.0 alpha\",\"revision\":\"448372887f6b\",\"format\":1}\n"}
	got, err := ProgramBuild(context.Background(), r, "gostfix:new")
	if err != nil {
		t.Fatalf("ProgramBuild() error = %v", err)
	}

	wantCommand := []string{
		"docker", "run", "--rm", "--pull", "never", "--network", "none",
		"--entrypoint", "/gostfix/bin/gostfix", "gostfix:new", "-version", "-json",
	}
	if !slices.Equal(r.command, wantCommand) {
		t.Errorf("command = %q, want %q", r.command, wantCommand)
	}
	if !r.hasDeadline {
		t.Fatal("runner context has no deadline")
	}
	if remaining := time.Until(r.deadline); remaining > time.Minute {
		t.Errorf("deadline is %v away, want at most one minute", remaining)
	}

	want := Build{Version: "0.1.0 alpha", Revision: "448372887f6b", Format: 1}
	if got != want {
		t.Errorf("Build = %+v, want %+v", got, want)
	}
}

func TestProgramBuildAnswers(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   Build
	}{
		{
			name:   "answer after warning",
			output: "warning: something happened\n{\"version\":\"0.1.0\",\"revision\":\"abc\",\"format\":1}\n",
			want:   Build{Version: "0.1.0", Revision: "abc", Format: 1},
		},
		{
			name:   "last JSON line counts",
			output: "{\"version\":\"old\",\"format\":1}\n{\"version\":\"new\",\"revision\":\"def\",\"format\":2}\n",
			want:   Build{Version: "new", Revision: "def", Format: 2},
		},
		{
			name:   "revision with plus",
			output: "{\"version\":\"0.1.0\",\"revision\":\"abcdef+\",\"format\":1}\n",
			want:   Build{Version: "0.1.0", Revision: "abcdef+", Format: 1},
		},
		{
			name:   "no revision",
			output: "{\"version\":\"0.1.0\",\"format\":1}\n",
			want:   Build{Version: "0.1.0", Format: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &programRunner{output: tt.output}
			got, err := ProgramBuild(context.Background(), r, "gostfix:new")
			if err != nil {
				t.Fatalf("ProgramBuild() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Build = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestProgramBuildErrors(t *testing.T) {
	tests := []struct {
		name   string
		output string
	}{
		{name: "empty output"},
		{name: "text without JSON", output: "no JSON here\n"},
		{name: "broken JSON", output: "{not json}\n"},
		{name: "JSON without version", output: "{\"revision\":\"abc\",\"format\":1}\n"},
		{name: "format zero", output: "{\"version\":\"0.1.0\",\"format\":0}\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &programRunner{output: tt.output}
			got, err := ProgramBuild(context.Background(), r, "gostfix:new")
			if err == nil {
				t.Fatal("ProgramBuild() error = nil, want an error")
			}
			if got != (Build{}) {
				t.Errorf("Build = %+v, want zero Build", got)
			}
			if errors.Is(err, ErrNoVersion) {
				t.Errorf("error = %v, must not be ErrNoVersion", err)
			}
			if trimmed := strings.TrimSpace(tt.output); trimmed != "" && !strings.Contains(err.Error(), trimmed) {
				t.Errorf("error = %q, want it to contain %q", err, trimmed)
			}
		})
	}
}

func TestProgramBuildOld(t *testing.T) {
	const output = "flag provided but not defined: -version\nUsage of gostfix:\n"

	t.Run("runner error", func(t *testing.T) {
		r := &programRunner{output: output, err: errors.New("exit status 1")}
		got, err := ProgramBuild(context.Background(), r, "gostfix:new")
		if !errors.Is(err, ErrNoVersion) {
			t.Errorf("error = %v, want ErrNoVersion", err)
		}
		if got != (Build{}) {
			t.Errorf("Build = %+v, want zero Build", got)
		}
	})

	t.Run("no runner error", func(t *testing.T) {
		r := &programRunner{output: output}
		got, err := ProgramBuild(context.Background(), r, "gostfix:new")
		if err == nil {
			t.Fatal("ProgramBuild() error = nil, want an error")
		}
		if errors.Is(err, ErrNoVersion) {
			t.Errorf("error = %v, must not be ErrNoVersion", err)
		}
		if got != (Build{}) {
			t.Errorf("Build = %+v, want zero Build", got)
		}
	})
}

func TestProgramBuildFails(t *testing.T) {
	runErr := errors.New("exit status 1")
	const output = "docker failed\n"
	r := &programRunner{output: output, err: runErr}
	got, err := ProgramBuild(context.Background(), r, "gostfix:new")
	if !errors.Is(err, runErr) {
		t.Errorf("error = %v, want it to wrap %v", err, runErr)
	}
	if !strings.Contains(err.Error(), strings.TrimSpace(output)) {
		t.Errorf("error = %q, want it to contain %q", err, strings.TrimSpace(output))
	}
	if errors.Is(err, ErrNoVersion) {
		t.Errorf("error = %v, must not be ErrNoVersion", err)
	}
	if got != (Build{}) {
		t.Errorf("Build = %+v, want zero Build", got)
	}
}
