package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// After an update a browser must not run the script that it has in its cache.
func TestScriptsHaveFingerprints(t *testing.T) {
	static := t.TempDir()
	if err := os.CopyFS(filepath.Join(static, "js"), os.DirFS("js")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(static, "css"), os.DirFS("css")); err != nil {
		t.Fatal(err)
	}
	addresses := func() []string {
		templater, err := NewTemplater("templates", static)
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`"/(js|css)/[^"]+"`).FindAllString(templater.ExecuteIndex(&struct {
			MailboxId, Version string
		}{}), -1)
	}
	before := addresses()
	if len(before) != 6 {
		t.Fatalf("addresses: %q", before)
	}
	for _, a := range before {
		if !regexp.MustCompile(`\?v=[0-9a-f]{12}"$`).MatchString(a) {
			t.Errorf("%s has no fingerprint", a)
		}
	}
	if again := addresses(); !slices.Equal(before, again) {
		t.Errorf("%q changed to %q without a reason", before, again)
	}
	if err := os.WriteFile(filepath.Join(static, "js", "index.js"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := 0
	for i, a := range addresses() {
		if a != before[i] {
			changed++
		}
	}
	if changed != 1 {
		t.Errorf("%d addresses changed, want only the one of index.js", changed)
	}

	srv, _, _, _, _ := newTestServer(t, false)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, before[0][1:len(before[0])-1], nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("%s: %d, %v", before[0], rec.Code, rec.Header())
	}
}
