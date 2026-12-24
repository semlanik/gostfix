package build

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
)

// revision is set by the linker: -ldflags "-X gostfix/internal/build.revision=REV".
var revision string

// Build identifies a gostfix.
type Build struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"` // "" is unknown, "abc1234+" has uncommitted changes
	Format   int    `json:"format,omitempty"`   // of the data, 0 is unknown
}

func (b Build) String() string {
	if b.Version == "" {
		return "unknown"
	}
	if b.Revision != "" {
		return fmt.Sprintf("%s (%s)", b.Version, b.Revision)
	}
	return b.Version
}

// Known tells whether equal builds are the same program.
func (b Build) Known() bool {
	return b.Version != "" && b.Revision != "" && !strings.HasSuffix(b.Revision, "+")
}

// DataFormat returns 1 if the format is unknown: everything newer has it.
func (b Build) DataFormat() int {
	if b.Format == 0 {
		return 1
	}
	return b.Format
}

// ThisBuild describes the running program.
func ThisBuild() Build {
	info, _ := debug.ReadBuildInfo()
	return Build{Version: Version, Revision: revisionOf(revision, info), Format: DataFormat}
}

// revisionOf returns the linked revision, or the one that "go build" stored.
func revisionOf(linked string, info *debug.BuildInfo) string {
	if linked != "" {
		rev, modified := strings.CutSuffix(linked, "+")
		return shortRevision(rev, modified)
	}
	if info == nil {
		return ""
	}

	var rev string
	modified := false
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			rev = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if rev == "" {
		return ""
	}
	return shortRevision(rev, modified)
}

func shortRevision(rev string, modified bool) string {
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if modified {
		rev += "+"
	}
	return rev
}

// WriteVersion writes the version of the running program.
func WriteVersion(w io.Writer, name string, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(ThisBuild())
	}
	_, err := fmt.Fprintf(w, "%s %s, data format %d\n", name, ThisBuild(), DataFormat)
	return err
}
