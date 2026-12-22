package wizard

import (
	"regexp"
	"testing"
)

func TestGeneratePassword(t *testing.T) {
	valid := regexp.MustCompile(`^[A-Za-z0-9]{20}$`)
	seen := map[string]bool{}
	used := map[rune]bool{}
	for range 500 {
		password, err := GeneratePassword(20)
		if err != nil || !valid.MatchString(password) || seen[password] {
			t.Fatalf("GeneratePassword = %q, %v (repeated: %v)", password, err, seen[password])
		}
		seen[password] = true
		for _, r := range password {
			used[r] = true
		}
	}
	if len(used) != 62 {
		t.Errorf("only %d of 62 characters are used", len(used))
	}
	if _, err := GeneratePassword(7); err == nil {
		t.Error("a short password was generated")
	}
}
