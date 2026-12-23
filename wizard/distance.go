package wizard

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Distance counts the commits between the installed build and the source.
type Distance struct {
	Known   bool
	Added   int // only the source has them
	Missing int // only the installed build has them
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// CommitDistance asks git. A revision that the source doesn't know gives the zero Distance.
func CommitDistance(ctx context.Context, r Runner, sourceDir string, installed, source Build) Distance {
	installedRevision := strings.TrimSuffix(installed.Revision, "+")
	sourceRevision := strings.TrimSuffix(source.Revision, "+")
	if !commitPattern.MatchString(installedRevision) || !commitPattern.MatchString(sourceRevision) {
		return Distance{}
	}
	if installedRevision == sourceRevision { // git isn't needed, a shallow clone knows it too
		return Distance{Known: true}
	}

	var out bytes.Buffer
	if err := r.Run(ctx, nil, &out, "git", "-C", sourceDir, "rev-parse", "--is-shallow-repository"); err != nil {
		return Distance{}
	}
	if strings.TrimSpace(out.String()) != "false" {
		return Distance{}
	}

	out.Reset()
	revisionRange := installedRevision + "..." + sourceRevision
	if err := r.Run(ctx, nil, &out, "git", "-C", sourceDir, "rev-list", "--left-right", "--count", revisionRange, "--"); err != nil {
		return Distance{}
	}

	fields := strings.Fields(out.String())
	if len(fields) != 2 {
		return Distance{}
	}
	missing, err := strconv.Atoi(fields[0])
	if err != nil || missing < 0 {
		return Distance{}
	}
	added, err := strconv.Atoi(fields[1])
	if err != nil || added < 0 {
		return Distance{}
	}

	return Distance{Known: true, Added: added, Missing: missing}
}

// Commits writes "1 commit" or "2 commits".
func Commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return strconv.Itoa(n) + " commits"
}

// report compares the source with the installed gostfix, "" if it isn't known.
func (d Distance) report() string {
	switch {
	case !d.Known:
		return ""
	case d.Added > 0 && d.Missing > 0:
		verb := "are"
		if d.Added == 1 {
			verb = "is"
		}
		return fmt.Sprintf("This source and the installed gostfix went different ways: %s %s only here, %d only in the installed one.\n", Commits(d.Added), verb, d.Missing)
	case d.Added > 0:
		return "This source is newer by " + Commits(d.Added) + ".\n"
	case d.Missing > 0:
		return "This source is OLDER: the installed gostfix has " + Commits(d.Missing) + " that it lacks.\n"
	}
	return "Both are of the same commit, but there are uncommitted changes.\n"
}
