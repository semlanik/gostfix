package utils

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestMessageIDs(t *testing.T) {
	tests := map[string][]string{
		"<a@example.com>":           {"<a@example.com>"},
		"<a@x>  <b@x>\t<c@x>":       {"<a@x>", "<b@x>", "<c@x>"},
		"<a@x><b@x>":                {"<a@x>", "<b@x>"},
		"<a@x> <b@x> <a@x>":         {"<a@x>", "<b@x>"},
		"Your mail of Monday <a@x>": {"<a@x>"},
		"":                          nil,
		"a@x":                       nil,
		"<>":                        nil,
		"<a b@x>":                   nil,
		"<ä@x>":                     nil,
		"<a\r\nBcc: eve@x>":         nil,
	}
	for header, want := range tests {
		if got := MessageIDs(header); !slices.Equal(got, want) {
			t.Errorf("MessageIDs(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestMessageIDsLimits(t *testing.T) {
	longest := "<" + strings.Repeat("a", 900) + ">"
	if got := MessageIDs(longest); !slices.Equal(got, []string{longest}) {
		t.Errorf("an id with 900 characters: %q", got)
	}
	tooLong := "<" + strings.Repeat("a", 901) + ">"
	if got := MessageIDs(tooLong); len(got) != 0 {
		t.Errorf("MessageIDs accepted a 901-character id: %q", got)
	}

	var header strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&header, "<%d@x> ", i)
	}
	ids := MessageIDs(header.String())
	if len(ids) != 50 {
		t.Fatalf("MessageIDs returned %d ids, want 50", len(ids))
	}
	if ids[0] != "<0@x>" || ids[1] != "<11@x>" || ids[len(ids)-1] != "<59@x>" {
		t.Errorf("MessageIDs kept %q, %q, and %q; want <0@x>, <11@x>, and <59@x>", ids[0], ids[1], ids[len(ids)-1])
	}
}

func TestMessageID(t *testing.T) {
	tests := map[string]string{
		"<a@x> <b@x>":            "<a@x>",
		"(by <mailer>) <real@x>": "<real@x>",
		"<20261229.1>":           "<20261229.1>",
		"":                       "",
		"a@x":                    "",
	}
	for header, want := range tests {
		if got := MessageID(header); got != want {
			t.Errorf("MessageID(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestNewMessageID(t *testing.T) {
	first := NewMessageID("alice@example.com")
	second := NewMessageID("alice@example.com")
	if first == second {
		t.Fatalf("NewMessageID returned the same id twice: %q", first)
	}
	for _, id := range []string{first, second} {
		if !strings.HasSuffix(id, "@example.com>") {
			t.Errorf("NewMessageID returned %q, want an @example.com domain", id)
		}
		if got := MessageIDs(id); !slices.Equal(got, []string{id}) {
			t.Errorf("MessageIDs(%q) = %q, want exactly the id", id, got)
		}
	}
	for _, sender := range []string{"alice", "alice@"} {
		if id := NewMessageID(sender); !strings.HasSuffix(id, "@localhost>") {
			t.Errorf("NewMessageID(%q) = %q, want a localhost domain", sender, id)
		}
	}
}
