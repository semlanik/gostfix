package common

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRevisionOf(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	tests := []struct {
		name   string
		linked string
		info   *debug.BuildInfo
		want   string
	}{
		{
			name:   "linked wins over info",
			linked: "linked",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: revision},
			}},
			want: "linked",
		},
		{
			name: "full revision is cut to twelve characters",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: revision},
			}},
			want: "0123456789ab",
		},
		{
			name: "modified true adds plus",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: revision},
				{Key: "vcs.modified", Value: "true"},
			}},
			want: "0123456789ab+",
		},
		{
			name: "modified false adds nothing",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: revision},
				{Key: "vcs.modified", Value: "false"},
			}},
			want: "0123456789ab",
		},
		{
			name: "short revision stays whole",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abc123"},
			}},
			want: "abc123",
		},
		{
			name: "info without vcs settings",
			info: &debug.BuildInfo{},
			want: "",
		},
		{
			name: "info nil",
			info: nil,
			want: "",
		},
		{
			name: "modified true without revision",
			info: &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.modified", Value: "true"},
			}},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := revisionOf(tt.linked, tt.info); got != tt.want {
				t.Fatalf("revisionOf() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Whoever builds an image may give the full commit.
func TestLinkedRevisionIsShort(t *testing.T) {
	const full = "0123456789abcdef0123456789abcdef01234567"
	for linked, want := range map[string]string{full: "0123456789ab", full + "+": "0123456789ab+", "0123456789ab+": "0123456789ab+"} {
		if got := revisionOf(linked, nil); got != want {
			t.Errorf("revisionOf(%q) = %q, want %q", linked, got, want)
		}
	}
}

func TestWriteVersionText(t *testing.T) {
	var output strings.Builder
	if err := WriteVersion(&output, "gostfix", false); err != nil {
		t.Fatalf("WriteVersion() error = %v", err)
	}
	want := fmt.Sprintf("%s %s, data format %d\n", "gostfix", ThisBuild(), DataFormat)
	if got := output.String(); got != want {
		t.Fatalf("WriteVersion() output = %q, want %q", got, want)
	}
}

func TestWriteVersionJSON(t *testing.T) {
	var output strings.Builder
	if err := WriteVersion(&output, "gostfix", true); err != nil {
		t.Fatalf("WriteVersion() error = %v", err)
	}
	got := output.String()
	if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") {
		t.Fatalf("WriteVersion() output = %q, want exactly one trailing newline", got)
	}
	var build Build
	if err := json.Unmarshal([]byte(got), &build); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if build != ThisBuild() {
		t.Fatalf("decoded build = %#v, want %#v", build, ThisBuild())
	}
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestWriteVersionError(t *testing.T) {
	writeErr := errors.New("write failed")
	for _, asJSON := range []bool{false, true} {
		t.Run(fmt.Sprintf("asJSON=%t", asJSON), func(t *testing.T) {
			var w io.Writer = errorWriter{err: writeErr}
			if err := WriteVersion(w, "gostfix", asJSON); !errors.Is(err, writeErr) {
				t.Fatalf("WriteVersion() error = %v, want %v", err, writeErr)
			}
		})
	}
}

// A test binary has no commit, so it is set like the linker does.
func TestWriteVersionWithCommit(t *testing.T) {
	original := revision
	t.Cleanup(func() { revision = original })
	for _, rev := range []string{"448372887f6b", "448372887f6b+"} {
		revision = rev
		if want := (Build{Version: Version, Revision: rev, Format: DataFormat}); ThisBuild() != want {
			t.Errorf("ThisBuild() = %+v, want %+v", ThisBuild(), want)
		}
		var text, asJSON strings.Builder
		if err := errors.Join(WriteVersion(&text, "gostfix", false), WriteVersion(&asJSON, "gostfix", true)); err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("gostfix %s (%s), data format %d\n", Version, rev, DataFormat); text.String() != want {
			t.Errorf("text %q, want %q", text.String(), want)
		}
		if want := fmt.Sprintf(`{"version":%q,"revision":%q,"format":%d}`+"\n", Version, rev, DataFormat); asJSON.String() != want {
			t.Errorf("JSON %q, want %q", asJSON.String(), want)
		}
	}
}
