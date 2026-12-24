package wizard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// realGit runs only git.
type realGit struct{}

func (realGit) Run(ctx context.Context, _ io.Reader, out io.Writer, name string, args ...string) error {
	if name != "git" {
		return errors.New("unexpected command " + name)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

type gitRepository struct {
	t   *testing.T
	dir string
}

func newGitRepository(t *testing.T) gitRepository {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
	}
	// Neither the settings of the user matter, nor the variables of a hook that
	// runs the tests: GIT_DIR would win over -C.
	for _, variable := range os.Environ() {
		if name, value, _ := strings.Cut(variable, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value) // restores it afterwards
			_ = os.Unsetenv(name)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	g := gitRepository{t, t.TempDir()}
	g.git("init", "-q", "-b", "main")
	return g
}

func (g gitRepository) git(args ...string) string {
	g.t.Helper()
	args = append([]string{"-C", g.dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (g gitRepository) write(name, content string) {
	g.t.Helper()
	path := filepath.Join(g.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		g.t.Fatal(err)
	}
}

func (g gitRepository) commit(text string) Build {
	g.t.Helper()
	g.git("commit", "-q", "--allow-empty", "-m", text)
	return Build{Version: "1.0", Revision: g.git("rev-parse", "--short=12", "HEAD"), Format: 1}
}

func TestGitDistance(t *testing.T) {
	g := newGitRepository(t)
	first := g.commit("1")
	g.commit("2")
	third := g.commit("3")
	g.git("checkout", "-q", "-b", "other", first.Revision)
	other := g.commit("4")
	changed := third
	changed.Revision += "+"

	for name, tt := range map[string]struct {
		installed, source Build
		want              Distance
	}{
		"newer":          {first, third, Distance{Known: true, Added: 2}},
		"older":          {third, first, Distance{Known: true, Missing: 2}},
		"different ways": {other, third, Distance{Known: true, Added: 2, Missing: 1}},
		"changed":        {third, changed, Distance{Known: true}},
		"unknown commit": {Build{Version: "1.0", Revision: "123456789abc"}, third, Distance{}},
	} {
		if got := CommitDistance(context.Background(), realGit{}, g.dir, tt.installed, tt.source); got != tt.want {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}

	shallow := gitRepository{t, t.TempDir()}
	shallow.git("clone", "-q", "--depth", "1", "--branch", "main", "file://"+g.dir, ".")
	shallow.git("fetch", "-q", "--depth", "1", "origin", "other:other")
	if got := CommitDistance(context.Background(), realGit{}, shallow.dir, other, third); got != (Distance{}) {
		t.Errorf("shallow: %+v", got)
	}
}

func TestGitSourceBuild(t *testing.T) {
	g := newGitRepository(t)
	g.write("internal/build/version.go", "package build\n\nconst (\n\tVersion = \"1.0\"\n\tDataFormat = 1\n)\n")
	g.write(".dockerignore", ".git\ndocs\n/gostfix\n**/*.pb.go\n")
	g.write(".gitignore", "ignored.go\n")
	g.git("add", ".")
	clean := g.commit("1")

	check := func(name string, want string) {
		t.Helper()
		got, err := SourceBuild(context.Background(), realGit{}, g.dir)
		if err != nil || got != (Build{Version: "1.0", Revision: want, Format: 1}) {
			t.Errorf("%s: %+v, %v, want revision %s", name, got, err, want)
		}
	}
	check("clean", clean.Revision)
	for name, changes := range map[string]bool{
		"main2.go":                    true,
		"web/js/new.js":               true,
		"web/docs/new.js":             true,
		"common/new.proto":            true,
		"docker/entrypoint.sh":        true,
		"go.work":                     true,
		"new/\"quoted\" \u00fcber.go": true,
		"main_new_test.go":            false,
		"gostfix":                     false,
		"notes.txt":                   false,
		"docs/example.go":             false,
		"ignored.go":                  false,
	} {
		g.write(name, "x")
		want := clean.Revision
		if changes {
			want += "+"
		}
		check(name, want)
		if err := os.Remove(filepath.Join(g.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	g.git("rm", "-q", ".dockerignore")
	clean = g.commit("nothing is excluded")
	check("without .dockerignore", clean.Revision)
	g.write("docs/example.go", "x")
	check("docs without .dockerignore", clean.Revision+"+")
	if err := os.RemoveAll(filepath.Join(g.dir, "docs")); err != nil {
		t.Fatal(err)
	}
	g.write("internal/build/version.go", "package build\n\nconst Version = \"1.0\"\n")
	check("changed file", clean.Revision+"+")
	g.git("checkout", "-q", ".")
	g.git("mv", ".gitignore", "renamed")
	check("renamed file", clean.Revision+"+")
}

// The wizard runs as root, and the source may belong to a user.
func TestGitSourceOfAnotherUser(t *testing.T) {
	g := newGitRepository(t)
	g.write("internal/build/version.go", "package build\n\nconst Version = \"1.0\"\n")
	g.git("add", ".")
	first := g.commit("1")
	second := g.commit("2")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(g.dir, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	if exec.Command("git", "-C", g.dir, "rev-parse", "HEAD").Run() == nil {
		t.Skip("this git doesn't check the owner")
	}
	for _, dir := range []string{g.dir, link} {
		if got, err := SourceBuild(context.Background(), realGit{}, dir); err != nil || got.Revision != second.Revision {
			t.Errorf("SourceBuild(%s) = %+v, %v, want %s", dir, got, err, second.Revision)
		}
		if got := CommitDistance(context.Background(), realGit{}, dir, first, second); got != (Distance{Known: true, Added: 1}) {
			t.Errorf("CommitDistance(%s) = %+v", dir, got)
		}
	}
}

func TestSourceBuildReportsGit(t *testing.T) {
	g := newGitRepository(t)
	g.write("internal/build/version.go", "package build\n\nconst Version = \"1.0\"\n")
	if err := os.WriteFile(filepath.Join(g.dir, ".git", "HEAD"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := SourceBuild(context.Background(), realGit{}, g.dir); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Errorf("SourceBuild = %+v, %v", got, err)
	}
}

func TestDistanceReport(t *testing.T) {
	const newer, older, ways, same = "is newer by", "is OLDER", "different ways", "uncommitted changes"
	installed, src := oldBuild, newBuild
	for name, tt := range map[string]struct {
		d         Distance
		downgrade bool
		want      string // "" is nothing
		label     string
	}{
		"newer":     {Distance{true, 16, 0}, false, "This source is newer by 16 commits.", "Update gostfix to "},
		"newer 1":   {Distance{true, 1, 0}, false, "This source is newer by 1 commit.", "Update gostfix to "},
		"older":     {Distance{true, 0, 16}, true, "This source is OLDER: the installed gostfix has 16 commits that it lacks.", "Replace gostfix by the older "},
		"ways":      {Distance{true, 2, 1}, false, "This source and the installed gostfix went different ways: 2 commits are only here, 1 only in the installed one.", "Replace gostfix by "},
		"same":      {Distance{true, 0, 0}, false, "Both are of the same commit, but there are uncommitted changes.", "Update gostfix to "},
		"not known": {Distance{}, false, "It isn't known which one is newer: this source doesn't have the installed commit, or its history is incomplete. \"git fetch\" may help, in a shallow clone \"git fetch --unshallow\".", "Replace gostfix by "},
	} {
		t.Run(name, func(t *testing.T) {
			i := Inspection{Options: testOptions(t), StateOK: true}
			i.AddVersions(Versions{Checked: true, Installed: installed, Source: src, Distance: tt.d})
			if got := i.Versions.Downgrade(); got != tt.downgrade {
				t.Errorf("Downgrade() = %v", got)
			}
			report := i.Report()
			if !strings.Contains(report, tt.want) {
				t.Errorf("the report misses %q:\n%s", tt.want, report)
			}
			for _, part := range []string{newer, older, ways, same} {
				if strings.Contains(report, part) && !strings.Contains(tt.want, part) {
					t.Errorf("the report has %q:\n%s", part, report)
				}
			}
			var out bytes.Buffer
			if _, err := AskAction(context.Background(), FormIO{In: strings.NewReader("1\n"), Out: &out, Accessible: true}, i); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tt.label+src.String()) {
				t.Errorf("the menu misses %q:\n%s", tt.label+src.String(), out.String())
			}
		})
	}

	// Without a commit there is nothing to say, the first update is like that.
	for _, v := range []Versions{
		{Checked: true, Installed: Build{Version: "0.1.0"}, Source: src},
		{Checked: true, Installed: installed, Source: Build{Version: "0.2.0"}},
	} {
		i := Inspection{Options: testOptions(t), StateOK: true}
		i.AddVersions(v)
		if report := i.Report(); strings.Contains(report, "newer") {
			t.Errorf("without a commit:\n%s", report)
		}
		var out bytes.Buffer
		if _, err := AskAction(context.Background(), FormIO{In: strings.NewReader("1\n"), Out: &out, Accessible: true}, i); err != nil {
			t.Fatal(err)
		}
		if want := "Update gostfix to " + v.Source.String(); !strings.Contains(out.String(), want) {
			t.Errorf("the menu misses %q:\n%s", want, out.String())
		}
	}

	// Something else is more important.
	for name, change := range map[string]func(*Inspection){
		"unfinished": func(i *Inspection) { i.Options.Attempt = &Recovery{Build: installed} },
		"format":     func(i *Inspection) { i.Versions.Installed.Format = 2 },
		"same build": func(i *Inspection) { i.Versions.Source = i.Versions.Installed },
	} {
		i := Inspection{Options: testOptions(t), StateOK: true}
		i.AddVersions(Versions{Checked: true, Installed: installed, Source: src, Distance: Distance{true, 0, 16}})
		change(&i)
		if report := i.Report(); strings.Contains(report, older) || strings.Contains(report, "newer") {
			t.Errorf("%s:\n%s", name, report)
		}
	}
}
