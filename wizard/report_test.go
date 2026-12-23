package wizard

import (
	"bytes"
	"image/color"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// The line that compares the versions has to be noticed.
func TestReportHighlightsTheComparison(t *testing.T) {
	build := func(revision string) Build { return Build{Version: "1.0", Revision: revision, Format: 1} }
	installed := build("aaaaaaaaaaaa")
	for name, tt := range map[string]struct {
		versions Versions
		line     string
		style    lipgloss.Style
	}{
		"same":        {Versions{Source: installed}, "gostfix is up to date.", goodStyle},
		"newer":       {Versions{Source: build("bbbbbbbbbbbb"), Distance: Distance{Known: true, Added: 2}}, "This source is newer by 2 commits.", goodStyle},
		"uncommitted": {Versions{Source: build("aaaaaaaaaaaa+"), Distance: Distance{Known: true}}, "Both are of the same commit, but there are uncommitted changes.", attentionStyle},
		"older":       {Versions{Source: build("bbbbbbbbbbbb"), Distance: Distance{Known: true, Missing: 2}}, "This source is OLDER: the installed gostfix has 2 commits that it lacks.", attentionStyle},
		"diverged":    {Versions{Source: build("bbbbbbbbbbbb"), Distance: Distance{Known: true, Added: 1, Missing: 2}}, "This source and the installed gostfix went different ways: 1 commit is only here, 2 only in the installed one.", attentionStyle},
		"not known":   {Versions{Source: build("bbbbbbbbbbbb")}, "It isn't known which one is newer: this source doesn't have the installed commit, or its history is incomplete. \"git fetch\" may help, in a shallow clone \"git fetch --unshallow\".", attentionStyle},
	} {
		t.Run(name, func(t *testing.T) {
			tt.versions.Checked, tt.versions.Installed = true, installed
			i := Inspection{StateOK: true, Versions: tt.versions}
			if !strings.Contains(i.Report(), "\n"+tt.line+"\n\n") {
				t.Errorf("the report misses %q:\n%s", tt.line, i.Report())
			}
			colored := i.report(lipgloss.Style.Render)
			if want := "\n" + tt.style.Render(tt.line) + "\n\n"; !strings.Contains(colored, want) {
				t.Errorf("the line isn't highlighted:\n%q", colored)
			}

			// Files and pipes get no escape sequences.
			var out bytes.Buffer
			if err := i.WriteReport(&out); err != nil {
				t.Fatal(err)
			}
			if out.String() != i.Report()+"\n" {
				t.Errorf("without a terminal: %q", out.String())
			}
		})
	}
}

func TestHighlightsAreReadable(t *testing.T) {
	for name, style := range map[string]lipgloss.Style{"good": goodStyle, "attention": attentionStyle} {
		if !style.GetBold() {
			t.Errorf("%s isn't bold", name)
		}
		for _, background := range []color.Color{color.Black, color.White} {
			if ratio := contrast(style.GetForeground(), background); ratio < 3 {
				t.Errorf("the contrast of %s on %v is only %.1f", name, background, ratio)
			}
		}
	}
	if goodStyle.GetForeground() == attentionStyle.GetForeground() {
		t.Error("both have the same color")
	}
}
