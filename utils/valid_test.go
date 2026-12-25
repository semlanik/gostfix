package utils

import (
	"strings"
	"testing"
)

func TestValidLocalPart(t *testing.T) {
	for name, want := range map[string]bool{
		"bob": true, "b": true, "bob.smith": true, "bob_smith-2": true, "2bob": true, strings.Repeat("a", 64): true,
		"": false, "Bob": false, ".bob": false, "bob.": false, "bob..smith": false, "-bob": false, "bob+shop": false,
		"../bob": false, "a/b": false, "a\tb": false, "bob\n": false, `"bob"`: false, strings.Repeat("a", 65): false,
	} {
		if got := ValidLocalPart(name); got != want {
			t.Errorf("ValidLocalPart(%q) = %v", name, got)
		}
	}
}

func TestValidMailbox(t *testing.T) {
	for address, want := range map[string]bool{
		"bob@example.com": true, "bob+shop@example.com": true, "o'neil@example.com": true,
		"": false, "bob": false, "Bob@example.com": false, "a/../../b@example.com": false, `"a/b"@example.com`: false,
		"\"a\\\tb\"@example.com": false, "bob@example.com\n": false, strings.Repeat("a", 250) + "@example.com": false,
	} {
		if got := ValidMailbox(address); got != want {
			t.Errorf("ValidMailbox(%q) = %v", address, got)
		}
	}
}

func TestValidPassword(t *testing.T) {
	for length, want := range map[int]bool{0: false, 7: false, 8: true, 72: true, 73: false} {
		if got := ValidPassword(strings.Repeat("x", length)); got != want {
			t.Errorf("%d bytes: %v", length, got)
		}
	}
	if ValidPassword(strings.Repeat("ä", 37)) {
		t.Error("74 bytes in 37 characters are accepted")
	}
}
