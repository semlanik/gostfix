package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/mailcrypt"
)

// lockedServer has an encrypted mail. isLocked reads it like a page does.
func lockedServer(t *testing.T) (srv *Server, st *fakeWebStorage, au *fakeWebAuth, isLocked func([]*http.Cookie) bool) {
	t.Helper()
	srv, st, au, _, _ = newTestServer(t, false)
	st.key, st.sealed["m1"] = mailcrypt.NewAccountKey(), true
	return srv, st, au, func(cookies []*http.Cookie) bool {
		t.Helper()
		answer := new(apiv1.GetMailResponse)
		if code, _ := webCall(t, srv, cookies, apiv1.MailService_GetMail_FullMethodName, &apiv1.GetMailRequest{Id: "m1"}, answer); code != "0" {
			t.Fatalf("code %s", code)
		}
		if answer.Locked == (answer.PlainText != "") {
			t.Errorf("%v", answer)
		}
		return answer.Locked
	}
}

func TestLoginUnlocksMails(t *testing.T) {
	srv, st, _, isLocked := lockedServer(t)
	cookies := loginCookies(t, srv, alice, fakePassword)
	if len(st.resumed) != 1 {
		t.Errorf("the conversions of %q were resumed, want them once", st.resumed)
	}
	if isLocked(cookies) {
		t.Error("the mail is locked")
	}
}

func TestLoginWithoutKeys(t *testing.T) {
	srv, st, _, isLocked := lockedServer(t)
	st.keyErr, st.key = common.ErrKeysLocked, nil
	if !isLocked(loginCookies(t, srv, alice, fakePassword)) {
		t.Error("the mail isn't locked")
	}
}

// The key lives as long as the last session of the user.
func TestLogoutLocksMails(t *testing.T) {
	srv, st, _, isLocked := lockedServer(t)
	key := st.key
	request(srv, http.MethodGet, "/logout", nil, loginCookies(t, srv, alice, fakePassword))
	// The next login doesn't get the key.
	st.key, st.keyErr = nil, common.ErrKeysLocked
	second := loginCookies(t, srv, alice, fakePassword)
	st.key = key
	if !isLocked(second) {
		t.Error("the key is still there after the logout")
	}
}

// A token that isn't valid anymore takes the key with it.
func TestInvalidTokenLocksMails(t *testing.T) {
	srv, _, au, isLocked := lockedServer(t)
	cookies := loginCookies(t, srv, alice, fakePassword)
	au.mu.Lock()
	token := au.tokens[alice]
	au.tokens[alice] = "another"
	au.mu.Unlock()
	if code, _ := webCall(t, srv, cookies, apiv1.MailService_GetMail_FullMethodName, &apiv1.GetMailRequest{Id: "m1"}, nil); code != "16" {
		t.Errorf("code %s", code)
	}
	au.mu.Lock()
	au.tokens[alice] = token
	au.mu.Unlock()
	if !isLocked(cookies) {
		t.Error("the key is still there")
	}
}

// The administrator sets another password while an older session is open: its
// key must not hide that the recovery key is needed.
func TestLockedKeysInOlderSession(t *testing.T) {
	for _, name := range []string{"next login", "recovery", "off"} {
		t.Run(name, func(t *testing.T) {
			srv, st, _, _ := lockedServer(t)
			st.encryption = []common.MailboxEncryption{{Email: alice, State: common.EncryptionOn}}
			older := loginCookies(t, srv, alice, fakePassword)
			locked := func() bool {
				answer := new(apiv1.GetEncryptionResponse)
				webCall(t, srv, older, apiv1.SettingsService_GetEncryption_FullMethodName, &apiv1.GetEncryptionRequest{}, answer)
				return answer.Locked
			}
			if locked() {
				t.Fatal("locked too early")
			}
			st.key, st.keyErr = nil, common.ErrKeysLocked
			switch name {
			case "next login":
				loginCookies(t, srv, alice, fakePassword)
			case "recovery":
				st.actionErr = common.ErrKeysLocked
				webCall(t, srv, older, apiv1.SettingsService_CreateRecoveryKey_FullMethodName, &apiv1.CreateRecoveryKeyRequest{Password: fakePassword}, nil)
			case "off": // it works without the keys
				webCall(t, srv, older, apiv1.SettingsService_SetEncryption_FullMethodName, &apiv1.SetEncryptionRequest{Password: fakePassword, Mailbox: alice}, nil)
			}
			if !locked() {
				t.Error("the settings don't ask for the recovery key")
			}
		})
	}
}

func TestSettingsPage(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, newRequest(http.MethodGet, "/settings", nil, loginCookies(t, srv, alice, fakePassword)))
	page := rec.Body.String()
	for _, part := range []string{"/js/api.js", "/js/view.js", "/js/encryption.js", `id="encryptionDialog"`, `id="recoveryDialog"`, `id="encryptionMailboxes"`, "Alice Smith"} {
		if !strings.Contains(page, part) {
			t.Errorf("the settings page misses %s", part)
		}
	}
	if strings.Contains(page, `maxlength="28"`) {
		t.Error("a password of 72 characters doesn't fit")
	}
}
