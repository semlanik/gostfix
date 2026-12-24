package wizard

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

type distanceRunner struct {
	shallow    string
	shallowErr error
	output     string
	err        error
	commands   [][]string
}

func (r *distanceRunner) Run(_ context.Context, _ io.Reader, out io.Writer, name string, args ...string) error {
	r.commands = append(r.commands, append([]string{name}, args...))
	if slices.Contains(args, "--is-shallow-repository") {
		_, _ = io.WriteString(out, r.shallow)
		return r.shallowErr
	}
	_, _ = io.WriteString(out, r.output)
	return r.err
}

func TestCommitDistanceCommand(t *testing.T) {
	r := &distanceRunner{shallow: "false\n", output: "2\t16\n"}
	got := CommitDistance(context.Background(), r, "/src", Build{Revision: "3a9ce3b11111+"}, Build{Revision: "448372887f6b"})
	want := Distance{Known: true, Added: 16, Missing: 2}
	if got != want {
		t.Fatalf("CommitDistance() = %+v, want %+v", got, want)
	}
	wantCommands := [][]string{
		{"git", "-c", "safe.directory=/src", "-C", "/src", "rev-parse", "--is-shallow-repository"},
		{"git", "-c", "safe.directory=/src", "-C", "/src", "rev-list", "--left-right", "--count", "3a9ce3b11111...448372887f6b", "--"},
	}
	if len(r.commands) != len(wantCommands) {
		t.Fatalf("ran %d commands, want %d: %v", len(r.commands), len(wantCommands), r.commands)
	}
	for i := range wantCommands {
		if !slices.Equal(r.commands[i], wantCommands[i]) {
			t.Errorf("command %d = %v, want %v", i, r.commands[i], wantCommands[i])
		}
	}
}

func TestCommitDistanceOutput(t *testing.T) {
	tests := []struct {
		output string
		want   Distance
	}{
		{output: "0\t16\n", want: Distance{Known: true, Added: 16}},
		{output: "16\t0\n", want: Distance{Known: true, Missing: 16}},
		{output: "0\t0\n", want: Distance{Known: true}},
		{output: ""},
		{output: "5"},
		{output: "1 2 3"},
		{output: "a b"},
		{output: "-1 2"},
		{output: "warning: x\n0\t1\n"},
	}
	for _, test := range tests {
		t.Run(test.output, func(t *testing.T) {
			r := &distanceRunner{shallow: "false\n", output: test.output}
			got := CommitDistance(context.Background(), r, "/src", Build{Revision: "3a9ce3b11111"}, Build{Revision: "448372887f6b"})
			if got != test.want {
				t.Errorf("CommitDistance() = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestCommitDistanceRevisions(t *testing.T) {
	invalid := []string{
		"",
		"+",
		"abc123",
		"ABCDEF1234",
		"--output=/tmp/x",
		"448372887f6b++",
		strings.Repeat("a", 41),
		"HEAD",
	}
	for _, revision := range invalid {
		for _, installed := range []bool{true, false} {
			name := revision + " as source"
			if installed {
				name = revision + " as installed"
			}
			t.Run(name, func(t *testing.T) {
				r := &distanceRunner{shallow: "false\n", output: "0\t0\n"}
				installedBuild := Build{Revision: "3a9ce3b11111"}
				sourceBuild := Build{Revision: "448372887f6b"}
				if installed {
					installedBuild.Revision = revision
				} else {
					sourceBuild.Revision = revision
				}
				got := CommitDistance(context.Background(), r, "/src", installedBuild, sourceBuild)
				if got != (Distance{}) {
					t.Errorf("CommitDistance() = %+v, want Distance{}", got)
				}
				if len(r.commands) != 0 {
					t.Errorf("ran commands for invalid revision: %v", r.commands)
				}
			})
		}
	}

	for _, revision := range []string{strings.Repeat("a", 7), strings.Repeat("a", 40)} {
		for _, installed := range []bool{true, false} {
			name := revision + " as source"
			if installed {
				name = revision + " as installed"
			}
			t.Run(name, func(t *testing.T) {
				r := &distanceRunner{shallow: "false\n", output: "0\t0\n"}
				installedBuild := Build{Revision: "3a9ce3b11111"}
				sourceBuild := Build{Revision: "448372887f6b"}
				if installed {
					installedBuild.Revision = revision
				} else {
					sourceBuild.Revision = revision
				}
				_ = CommitDistance(context.Background(), r, "/src", installedBuild, sourceBuild)
				if len(r.commands) != 2 {
					t.Errorf("ran %d commands, want 2: %v", len(r.commands), r.commands)
				}
			})
		}
	}
}

// Both are known to be of the same commit, even in a shallow clone.
func TestCommitDistanceSameCommit(t *testing.T) {
	r := &distanceRunner{shallow: "true\n"}
	got := CommitDistance(context.Background(), r, "/src", Build{Revision: "3a9ce3b11111"}, Build{Revision: "3a9ce3b11111+"})
	if got != (Distance{Known: true}) || len(r.commands) != 0 {
		t.Errorf("CommitDistance() = %+v, commands %v", got, r.commands)
	}
}

func TestCommitDistanceShallow(t *testing.T) {
	tests := []struct {
		name       string
		shallow    string
		shallowErr error
	}{
		{name: "true", shallow: "true\n"},
		{name: "empty", shallow: ""},
		{name: "error", shallow: "false\n", shallowErr: errors.New("shallow failed")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := &distanceRunner{shallow: test.shallow, shallowErr: test.shallowErr, output: "0\t1\n"}
			got := CommitDistance(context.Background(), r, "/src", Build{Revision: "3a9ce3b11111"}, Build{Revision: "448372887f6b"})
			if got != (Distance{}) {
				t.Errorf("CommitDistance() = %+v, want Distance{}", got)
			}
			if len(r.commands) != 1 {
				t.Errorf("ran %d commands, want 1: %v", len(r.commands), r.commands)
			}
		})
	}
}

func TestCommitDistanceFails(t *testing.T) {
	r := &distanceRunner{shallow: "false\n", output: "0\t1\n", err: errors.New("rev-list failed")}
	got := CommitDistance(context.Background(), r, "/src", Build{Revision: "3a9ce3b11111"}, Build{Revision: "448372887f6b"})
	if got != (Distance{}) {
		t.Errorf("CommitDistance() = %+v, want Distance{}", got)
	}
}
