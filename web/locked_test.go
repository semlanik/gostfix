package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/mailcrypt"
)

const lockedID = "5f8f8c448f8f8c448f8f8c44"

// lockedServer has one encrypted mail with one attachment, which can't be read
// without the key that the storage returns at the login.
func lockedServer(t *testing.T) (*fakeWebStorage, *fakeWebAuth, func(method, path string, cookies []*http.Cookie, header http.Header) *httptest.ResponseRecorder, func() []*http.Cookie) {
	t.Helper()
	srv, storage, auth, _, _ := newTestServer(t, false)
	storage.key = mailcrypt.NewAccountKey()
	storage.mails[lockedID] = &common.MailMetadata{Id: lockedID, Email: "alice@example.com", Folder: common.Inbox,
		Mail: &common.Mail{Header: &common.MailHeader{Subject: "Readable subject", From: "bob@example.net"}, Body: &common.MailBody{PlainText: "the hidden text",
			Attachments: []*common.AttachmentHeader{{Id: "secretfile", FileName: "readable-name.pdf"}}}}}
	storage.attachments["alice@example.com:secretfile"] = true
	storage.sealed[lockedID], storage.sealed["secretfile"] = true, true
	do := func(method, path string, cookies []*http.Cookie, header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		for name, values := range header {
			req.Header[name] = values
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	return storage, auth, do, func() []*http.Cookie { return loginCookies(t, srv, "alice@example.com", fakePassword) }
}

func TestLoginUnlocksMails(t *testing.T) {
	storage, _, do, login := lockedServer(t)
	cookies := login()
	if len(storage.resumed) != 1 {
		t.Errorf("the conversions of %q were resumed, want them once", storage.resumed)
	}
	mail := do(http.MethodGet, "/mail/"+lockedID, cookies, nil)
	if mail.Code != http.StatusOK || !strings.Contains(mail.Body.String(), "the hidden text") || mail.Header().Get("X-Mail-Locked") != "" ||
		mail.Header().Get("Cache-Control") != "no-store" || !strings.Contains(mail.Body.String(), "/assets/read.svg") {
		t.Errorf("%d %v\n%s", mail.Code, mail.Header(), mail.Body)
	}
	if !storage.readMarks[lockedID] {
		t.Error("the mail isn't marked as read")
	}
	file := do(http.MethodGet, "/attachment/secretfile", cookies, nil)
	if file.Code != http.StatusOK || file.Body.String() != "attachment-data" || file.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%d %v %q", file.Code, file.Header(), file.Body)
	}
	part := do(http.MethodGet, "/attachment/secretfile", cookies, http.Header{"Range": {"bytes=0-3"}})
	// Each part would decrypt the whole file again.
	if part.Code != http.StatusOK || part.Body.String() != "attachment-data" {
		t.Errorf("range: %d %q", part.Code, part.Body)
	}
}

func TestLockedMail(t *testing.T) {
	storage, _, do, login := lockedServer(t)
	storage.keyErr, storage.key = common.ErrKeysLocked, nil
	cookies := login() // works without the keys
	mail := do(http.MethodGet, "/mail/"+lockedID, cookies, nil)
	body := mail.Body.String()
	if mail.Code != http.StatusOK || mail.Header().Get("X-Mail-Locked") != "true" || mail.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%d %v", mail.Code, mail.Header())
	}
	if strings.Contains(body, "the hidden text") || !strings.Contains(body, "Readable subject") || !strings.Contains(body, "readable-name.pdf") || !strings.Contains(body, "recovery key") || !strings.Contains(body, "/assets/unread.svg") {
		t.Errorf("page:\n%s", body)
	}
	if storage.readMarks[lockedID] {
		t.Error("a mail that nobody could read is marked as read")
	}
	storage.mails[lockedID].Read = true
	if body := do(http.MethodGet, "/mail/"+lockedID, cookies, nil).Body.String(); !strings.Contains(body, "/assets/read.svg") {
		t.Error("a mail that was read before is shown as unread")
	}
	if file := do(http.MethodGet, "/attachment/secretfile", cookies, nil); file.Code != http.StatusLocked || strings.Contains(file.Body.String(), "attachment-data") {
		t.Errorf("attachment: %d %q", file.Code, file.Body)
	}
	if file := do(http.MethodGet, "/attachment/other", cookies, nil); file.Code != http.StatusNotFound {
		t.Errorf("missing attachment: %d", file.Code)
	}
}

// The key lives as long as the last session of the user.
func TestLogoutLocksMails(t *testing.T) {
	storage, _, do, login := lockedServer(t)
	first := login()
	key := storage.key
	do(http.MethodGet, "/logout", first, nil)
	// The next login doesn't get the key.
	storage.key, storage.keyErr = nil, common.ErrKeysLocked
	second := login()
	storage.key = key
	if mail := do(http.MethodGet, "/mail/"+lockedID, second, nil); mail.Header().Get("X-Mail-Locked") != "true" {
		t.Error("the key is still there after the logout")
	}
}

func TestEncryptionRoute(t *testing.T) {
	storage, _, do, login := lockedServer(t)
	storage.encryption = []common.MailboxEncryption{{Email: "alice@example.com", State: common.EncryptionOn, Total: 1}}
	if rec := do(http.MethodGet, "/settings/encryption", nil, nil); rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "mailboxes") {
		t.Errorf("without login: %d %s", rec.Code, rec.Body)
	}
	cookies := login()
	if rec := do(http.MethodGet, "/settings/encryption", cookies, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"locked":false`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	page := do(http.MethodGet, "/settings", cookies, nil).Body.String()
	for _, part := range []string{"/js/encryption.js", `id="encryptionDialog"`, `id="recoveryDialog"`, `id="encryptionMailboxes"`} {
		if !strings.Contains(page, part) {
			t.Errorf("the settings page misses %s", part)
		}
	}
	if strings.Contains(page, `maxlength="28"`) {
		t.Error("a password of 72 characters doesn't fit")
	}
}

// A token that isn't valid anymore takes the key with it.
func TestInvalidTokenLocksMails(t *testing.T) {
	storage, auth, do, login := lockedServer(t)
	cookies := login()
	auth.mu.Lock()
	token := auth.tokens["alice@example.com"]
	auth.tokens["alice@example.com"] = "another"
	auth.mu.Unlock()
	do(http.MethodGet, "/mail/"+lockedID, cookies, nil)
	auth.mu.Lock()
	auth.tokens["alice@example.com"] = token
	auth.mu.Unlock()
	if mail := do(http.MethodGet, "/mail/"+lockedID, cookies, nil); mail.Header().Get("X-Mail-Locked") != "true" {
		t.Errorf("the key is still there, key of the storage: %v", storage.key != nil)
	}
}

// The administrator sets another password while an older session is open: its
// key must not hide that the recovery key is needed.
func TestLockedKeysInOlderSession(t *testing.T) {
	for name, notice := range map[string]func(do func(action string) *httptest.ResponseRecorder, login func() []*http.Cookie){
		"next login": func(_ func(action string) *httptest.ResponseRecorder, login func() []*http.Cookie) { login() },
		"recovery":   func(do func(action string) *httptest.ResponseRecorder, _ func() []*http.Cookie) { do("recovery") },
		"off":        func(do func(action string) *httptest.ResponseRecorder, _ func() []*http.Cookie) { do("off") },
	} {
		t.Run(name, func(t *testing.T) {
			srv, storage, _, _, _ := newTestServer(t, false)
			storage.key = mailcrypt.NewAccountKey()
			storage.encryption = []common.MailboxEncryption{{Email: encryptionTestUser, State: common.EncryptionOn}}
			login := func() []*http.Cookie { return loginCookies(t, srv, encryptionTestUser, fakePassword) }
			older := login()
			locked := func() bool {
				return strings.Contains(encryptionRequest(t, srv, older, http.MethodGet, nil).Body.String(), `"locked":true`)
			}
			if locked() {
				t.Fatal("locked too early")
			}
			storage.key, storage.keyErr = nil, common.ErrKeysLocked
			notice(func(action string) *httptest.ResponseRecorder {
				if action != "off" { // it works without the keys
					storage.actionErr = common.ErrKeysLocked
				}
				return encryptionRequest(t, srv, older, http.MethodPost, url.Values{"action": {action}, "password": {fakePassword}, "mailbox": {encryptionTestUser}})
			}, login)
			if !locked() {
				t.Error("the settings don't ask for the recovery key")
			}
		})
	}
}
