package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gostfix/internal/build"
)

// The commit is only for people who are signed in.
func TestVersionOnPages(t *testing.T) {
	defer func(original func() build.Build) { thisBuild = original }(thisBuild)
	thisBuild = func() build.Build { return build.Build{Version: build.Version, Revision: "abcdef123456", Format: 1} }

	srv, _, _, _, _ := newTestServer(t, true)
	get := func(path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	cookies := loginCookies(t, srv, "alice@example.com", "secret")
	for _, tt := range []struct {
		path   string
		cookie []*http.Cookie
		code   int
		commit bool
	}{
		{"/m/0", cookies, http.StatusOK, true},
		{"/settings", cookies, http.StatusOK, true},
		{"/login", nil, http.StatusOK, false},
		{"/register", nil, http.StatusOK, false},
		{"/no-such-page", nil, 0, false},
		{"/attachment/none", cookies, http.StatusNotFound, false},
	} {
		rec := get(tt.path, tt.cookie)
		body := rec.Body.String()
		if tt.code != 0 && rec.Code != tt.code || tt.code == 0 && rec.Code < 400 {
			t.Errorf("%s: status %d", tt.path, rec.Code)
		}
		if !strings.Contains(body, "Gostfix mail "+build.Version) {
			t.Errorf("%s has no version:\n%.600s", tt.path, body)
		}
		if got := strings.Contains(body, build.Version+" (abcdef123456)"); got != tt.commit {
			t.Errorf("%s: commit = %v, want %v", tt.path, got, tt.commit)
		}
		if !tt.commit && strings.Contains(body, "abcdef") {
			t.Errorf("%s shows the commit", tt.path)
		}
	}
}
