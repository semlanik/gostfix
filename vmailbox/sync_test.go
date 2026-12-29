package vmailbox

import (
	"errors"
	"maps"
	"path/filepath"
	"testing"
)

func openMap(t *testing.T) VMailboxUtil {
	t.Helper()
	v := NewVMailboxLMDB()
	if err := v.Open(filepath.Join(t.TempDir(), "map.lmdb")); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close failed: %v", err)
		}
	})
	return v
}

func TestSyncCountsCorrections(t *testing.T) {
	v := openMap(t)
	for email, owner := range map[string]string{
		"a@example.com":    "a@example.com",
		"b@example.com":    "old@example.com",
		"gone@example.com": "a@example.com",
	} {
		if err := v.Add(email, owner); err != nil {
			t.Fatalf("Add(%q) failed: %v", email, err)
		}
	}

	wanted := map[string]string{
		"a@example.com":   "a@example.com",
		"b@example.com":   NoSender,
		"new@example.com": "a@example.com",
	}
	corrected, err := v.Sync(func() (map[string]string, error) { return wanted, nil })
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if corrected != 3 {
		t.Errorf("Sync corrected %d entries, want 3", corrected)
	}
	got, err := v.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if !maps.Equal(got, wanted) {
		t.Errorf("ReadAll = %v, want %v", got, wanted)
	}

	corrected, err = v.Sync(func() (map[string]string, error) { return wanted, nil })
	if err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}
	if corrected != 0 {
		t.Errorf("second Sync corrected %d entries, want 0", corrected)
	}
}

func TestSyncKeepsMapAfterError(t *testing.T) {
	v := openMap(t)
	original := map[string]string{"a@example.com": "a@example.com"}
	if err := v.Add("a@example.com", "a@example.com"); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	ownersErr := errors.New("owners failed")
	corrected, err := v.Sync(func() (map[string]string, error) { return nil, ownersErr })
	if corrected != 0 {
		t.Errorf("Sync corrected %d entries, want 0", corrected)
	}
	if !errors.Is(err, ownersErr) {
		t.Errorf("Sync error = %v, want %v", err, ownersErr)
	}
	got, err := v.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if !maps.Equal(got, original) {
		t.Errorf("ReadAll = %v, want unchanged %v", got, original)
	}
}

func TestSyncReadsMapFirst(t *testing.T) {
	v := openMap(t)
	if err := v.Add("a@example.com", "a@example.com"); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	corrected, err := v.Sync(func() (map[string]string, error) {
		if err := v.Add("late@example.com", "a@example.com"); err != nil {
			return nil, err
		}
		return map[string]string{"a@example.com": "a@example.com"}, nil
	})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if corrected != 0 {
		t.Errorf("Sync corrected %d entries, want 0", corrected)
	}
	got, err := v.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if got["late@example.com"] != "a@example.com" {
		t.Errorf("late@example.com is missing from map %v", got)
	}
}

func TestSyncIgnoresVanished(t *testing.T) {
	v := openMap(t)
	for _, email := range []string{"a@example.com", "gone@example.com"} {
		if err := v.Add(email, "a@example.com"); err != nil {
			t.Fatalf("Add(%q) failed: %v", email, err)
		}
	}

	corrected, err := v.Sync(func() (map[string]string, error) {
		if err := v.Remove("gone@example.com"); err != nil {
			return nil, err
		}
		return map[string]string{"a@example.com": "a@example.com"}, nil
	})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if corrected != 0 {
		t.Errorf("Sync corrected %d entries, want 0", corrected)
	}
	got, err := v.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	want := map[string]string{"a@example.com": "a@example.com"}
	if !maps.Equal(got, want) {
		t.Errorf("ReadAll = %v, want %v", got, want)
	}
}
