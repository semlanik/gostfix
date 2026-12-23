package wizard

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestHash(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"hello", []byte("hello"), "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Hash(tt.data); got != tt.want {
				t.Fatalf("Hash(%q) = %q, want %q", tt.data, got, tt.want)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	tests := []struct {
		name            string
		found, rendered []byte
		recorded        string
		want            Change
	}{
		{"unchanged", []byte("same"), []byte("same"), "anything", Unchanged},
		{"unchanged with empty recording", []byte("same"), []byte("same"), "", Unchanged},
		{"empty recording", []byte("found"), []byte("rendered"), "", Conflict},
		{"replace", []byte("old"), []byte("new"), hash("old"), Replace},
		{"keep user", []byte("user"), []byte("rendered"), hash("rendered"), KeepUser},
		{"conflict", []byte("found"), []byte("new"), hash("old"), Conflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Compare(tt.found, tt.rendered, tt.recorded); got != tt.want {
				t.Fatalf("Compare() = %v, want %v", got, tt.want)
			}
		})
	}
}
