/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/mailcrypt"
)

const encryptionTestUser = "alice@example.com"

func encryptionRequest(t *testing.T, srv *Server, cookies []*http.Cookie, method string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, "/settings/encryption", body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestEncryptionNotSignedIn(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	rec := encryptionRequest(t, srv, nil, http.MethodGet, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
	if len(st.calls) != 0 {
		t.Errorf("storage calls = %v, want none", st.calls)
	}
}

func TestEncryptionGet(t *testing.T) {
	tests := []struct {
		name       string
		forbidden  bool
		mailboxes  []common.MailboxEncryption
		key        *mailcrypt.AccountKey
		wantStatus int
		wantBody   string
	}{
		{
			name:       "allowed",
			wantStatus: http.StatusOK,
			wantBody:   `"allowed":true,"locked":false,"mailboxes":[]`,
		},
		{
			name:       "forbidden",
			forbidden:  true,
			wantStatus: http.StatusOK,
			wantBody:   `"allowed":false,"locked":false,"mailboxes":[]`,
		},
		{
			name: "mailbox fields",
			mailboxes: []common.MailboxEncryption{{
				Email: encryptionTestUser, State: common.EncryptionOn,
				Total: 10, Remaining: 3, Failed: 1, Waiting: true,
			}},
			wantStatus: http.StatusOK,
			wantBody: `"mailboxes":[{"email":"alice@example.com","state":"on","total":10,` +
				`"remaining":3,"failed":1,"waiting":true}]`,
		},
		{
			name: "locked without key",
			mailboxes: []common.MailboxEncryption{{
				Email: encryptionTestUser, State: common.EncryptionSealing,
			}},
			wantStatus: http.StatusOK,
			wantBody:   `"locked":true`,
		},
		{
			name: "not locked with key",
			mailboxes: []common.MailboxEncryption{{
				Email: encryptionTestUser, State: common.EncryptionOn,
			}},
			key:        &mailcrypt.AccountKey{},
			wantStatus: http.StatusOK,
			wantBody:   `"locked":false`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			srv.cfg.EncryptionForbidden = tt.forbidden
			st.encryption = tt.mailboxes
			st.key = tt.key
			cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
			rec := encryptionRequest(t, srv, cookies, http.MethodGet, nil)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %s, want it to contain %s", rec.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestEncryptionGetUnlockedAfterOn(t *testing.T) {
	for _, action := range []string{"on", "unlock"} {
		t.Run(action, func(t *testing.T) { testUnlockedAfter(t, action) })
	}
}

func testUnlockedAfter(t *testing.T, action string) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.encryption = []common.MailboxEncryption{{Email: encryptionTestUser, State: common.EncryptionOn}}
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
	rec := encryptionRequest(t, srv, cookies, http.MethodGet, nil)
	if !strings.Contains(rec.Body.String(), `"locked":true`) {
		t.Fatalf("body = %s, want locked true before", rec.Body.String())
	}
	st.key = &mailcrypt.AccountKey{} // the login didn't get it

	rec = encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
		"action": {action}, "password": {fakePassword}, "mailbox": {encryptionTestUser},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d", action, rec.Code)
	}
	rec = encryptionRequest(t, srv, cookies, http.MethodGet, nil)
	if !strings.Contains(rec.Body.String(), `"locked":false`) {
		t.Errorf("body = %s, want locked false", rec.Body.String())
	}
}

func TestEncryptionGetError(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.encryptionErr = errors.New("storage failure")
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
	rec := encryptionRequest(t, srv, cookies, http.MethodGet, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestEncryptionActions(t *testing.T) {
	tests := []struct {
		name         string
		action       string
		wantCall     string
		wantRecovery string
		wantResumed  bool
	}{
		{name: "on", action: "on", wantCall: "set alice@example.com private@example.com true", wantRecovery: "recover-me"},
		{name: "off", action: "off", wantCall: "set alice@example.com private@example.com false", wantRecovery: "recover-me"},
		{name: "recovery", action: "recovery", wantCall: "recovery alice@example.com", wantRecovery: "recover-me"},
		{name: "unlock", action: "unlock", wantCall: "unlock alice@example.com recover-me", wantResumed: true}, // no recovery key returned
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			st.recovery = "recover-me"
			st.key = &mailcrypt.AccountKey{}
			cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
			st.calls = nil
			st.resumed = nil
			rec := encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
				"action": {tt.action}, "password": {fakePassword},
				"mailbox": {"private@example.com"}, "recoveryKey": {"recover-me"},
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if len(st.calls) != 1 || st.calls[0] != tt.wantCall {
				t.Errorf("calls = %v, want [%s]", st.calls, tt.wantCall)
			}
			var resp struct {
				RecoveryKey string `json:"recoveryKey"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			if resp.RecoveryKey != tt.wantRecovery {
				t.Errorf("recoveryKey = %q, want %q", resp.RecoveryKey, tt.wantRecovery)
			}
			if tt.wantResumed && len(st.resumed) != 1 {
				t.Errorf("resumed = %v, want one entry", st.resumed)
			}
			if !tt.wantResumed && len(st.resumed) != 0 {
				t.Errorf("resumed = %v, want none", st.resumed)
			}
		})
	}
}

func TestEncryptionErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code int
	}{
		{"wrong password", common.ErrWrongPassword, http.StatusUnauthorized},
		{"forbidden", common.ErrEncryptionForbidden, http.StatusForbidden},
		{"keys locked", common.ErrKeysLocked, http.StatusConflict},
		{"user changed", common.ErrUserChanged, http.StatusConflict},
		{"wrong recovery key", common.ErrWrongRecoveryKey, http.StatusBadRequest},
		{"unknown mailbox", common.ErrUnknownMailbox, http.StatusBadRequest},
		{"internal", errors.New("internal failure"), http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			st.actionErr = tt.err
			cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
			rec := encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
				"action": {"on"}, "password": {fakePassword}, "mailbox": {encryptionTestUser},
			})
			if rec.Code != tt.code {
				t.Errorf("status = %d, want %d", rec.Code, tt.code)
			}
		})
	}
}

func TestEncryptionWrongPassword(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)
	rec := encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
		"action": {"recovery"}, "password": {"wrong-password"},
	})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestEncryptionUnknownActionAndMethod(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)

	rec := encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
		"action": {"bogus"}, "password": {fakePassword},
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown action status = %d, want 400", rec.Code)
	}

	rec = encryptionRequest(t, srv, cookies, http.MethodPut, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT status = %d, want 405", rec.Code)
	}

	if len(st.calls) != 0 {
		t.Errorf("storage calls = %v, want none", st.calls)
	}
}

func TestEncryptionCacheControl(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)

	requests := []struct {
		method string
		form   url.Values
	}{
		{http.MethodGet, nil},
		{http.MethodPost, url.Values{"action": {"recovery"}, "password": {fakePassword}}},
		{http.MethodPost, url.Values{"action": {"bogus"}}},
		{http.MethodPut, nil},
	}
	for _, tt := range requests {
		rec := encryptionRequest(t, srv, cookies, tt.method, tt.form)
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %v: Cache-Control = %q, want no-store", tt.method, tt.form, got)
		}
	}

	st.encryptionErr = errors.New("failure")
	rec := encryptionRequest(t, srv, cookies, http.MethodGet, nil)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("error response: Cache-Control = %q, want no-store", got)
	}
}

func TestEncryptionLogSecrets(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })

	srv, st, _, _, _ := newTestServer(t, false)
	st.actionErr = errors.New("internal failure")
	cookies := loginCookies(t, srv, encryptionTestUser, fakePassword)

	const password = "super-secret-password"
	const recoveryKey = "super-secret-recovery-key"
	st.password = password // a wrong one isn't logged at all
	encryptionRequest(t, srv, cookies, http.MethodPost, url.Values{
		"action": {"unlock"}, "password": {password}, "recoveryKey": {recoveryKey},
	})

	output := buf.String()
	if !strings.Contains(output, "internal failure") {
		t.Errorf("the error isn't logged: %q", output)
	}
	if strings.Contains(output, password) {
		t.Errorf("log contains the password: %s", output)
	}
	if strings.Contains(output, recoveryKey) {
		t.Errorf("log contains the recovery key: %s", output)
	}
}

// A password in the address would end in the logs of proxies.
func TestEncryptionIgnoresAddress(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	req := httptest.NewRequest(http.MethodPost, "/settings/encryption?action=on&password="+fakePassword, nil)
	for _, c := range loginCookies(t, srv, encryptionTestUser, fakePassword) {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || len(st.calls) != 0 {
		t.Errorf("status = %d, calls = %v", rec.Code, st.calls)
	}
}
