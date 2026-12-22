/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package setup

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gostfix/config"
)

func TestSetupHandlers(t *testing.T) {
	cfg := &config.GostfixConfig{
		SetupEnabled:  true,
		SetupPassword: "masterpassword",
		WebPort:       "65200",
	}
	s := NewSetup(cfg)

	// Welcome page
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}

	// Unauthenticated request redirects to /
	req = httptest.NewRequest(http.MethodGet, "/config", nil)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("unauthenticated GET /config status = %d, want 307", rec.Code)
	}

	// Wrong password redirects to /
	form := url.Values{"setupPassword": {"wrongpass"}}
	req = httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("wrong password POST /config status = %d, want 307", rec.Code)
	}

	// Correct password authenticates and sets cookie
	form = url.Values{"setupPassword": {"masterpassword"}}
	req = httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("valid POST /config status = %d, want 501", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected setup session cookie to be set")
	}

	// Subsequent authenticated GET routes using session cookie
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/config", http.StatusNotImplemented},
		{"/save", http.StatusNotImplemented},
		{"/recovery", http.StatusNotImplemented},
		{"/admin", http.StatusNotImplemented},
		{"/unknown", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("authenticated GET %s status = %d, want %d", tc.path, rec.Code, tc.want)
		}
	}
}
