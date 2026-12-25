/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/auth"
	"gostfix/common"
	"gostfix/config"
	"gostfix/db"
	"gostfix/mailcrypt"

	"github.com/gorilla/websocket"
)

type fakeWebStorage struct {
	mu          sync.Mutex
	users       map[string]*common.UserInfo
	emails      map[string][]string
	mails       map[string]*common.MailMetadata
	attachments map[string]bool
	notifier    common.Notifier
	savedMails  []*common.Mail
	updatedMap  any
	deletedIDs  []string
	readMarks   map[string]bool

	password      string          // of all users
	sealed        map[string]bool // mails and attachments that need key
	key           *mailcrypt.AccountKey
	keyErr        error // of OpenKeys
	encryption    []common.MailboxEncryption
	encryptionErr error
	recovery      string
	actionErr     error
	calls         []string // of the actions in the settings
	resumed       []string
	total         *uint32 // of all folders, nil: 2
	frame         *common.Frame
}

func newFakeWebStorage() *fakeWebStorage {
	return &fakeWebStorage{
		users: map[string]*common.UserInfo{
			"alice@example.com": {User: "alice@example.com", FullName: "Alice Smith"},
		},
		emails: map[string][]string{
			"alice@example.com": {"alice@example.com", "alias@example.com"},
		},
		mails: map[string]*common.MailMetadata{
			"m1": {
				Id:     "m1",
				Email:  "alice@example.com",
				User:   "alice@example.com",
				Folder: common.Inbox,
				Read:   false,
				Mail: &common.Mail{
					Header: &common.MailHeader{From: "bob@example.com", To: "alice@example.com", Subject: "Hello"},
					Body:   &common.MailBody{PlainText: "Line 1\nLine 2"},
				},
			},
			"m2": {
				Id:     "m2",
				Email:  "alice@example.com",
				User:   "alice@example.com",
				Folder: common.Inbox,
				Read:   true,
				Mail: &common.Mail{
					Header: &common.MailHeader{From: "bob@example.com", To: "alice@example.com", Subject: "HTML Mail"},
					Body:   &common.MailBody{RichText: "<html><head><title>t</title></head><body><p>Body</p></body></html>"},
				},
			},
		},
		attachments: map[string]bool{"alice@example.com:att1": true},
		readMarks:   map[string]bool{},
		password:    fakePassword,
		sealed:      map[string]bool{},
	}
}

func (f *fakeWebStorage) AddUser(user, password, fullName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[user] = &common.UserInfo{User: user, FullName: fullName}
	f.emails[user] = []string{user}
	return nil
}

func (f *fakeWebStorage) ChangeUser(user, oldPassword, password, fullName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if oldPassword != f.password {
		return common.ErrWrongPassword
	}
	if u, ok := f.users[user]; ok && fullName != "" {
		u.FullName = fullName
	}
	return nil
}

func (f *fakeWebStorage) GetUserInfo(user string) (*common.UserInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[user]; ok {
		return u, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeWebStorage) GetEmails(user string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if list, ok := f.emails[user]; ok {
		return list, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeWebStorage) CheckEmailExists(email string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, list := range f.emails {
		for _, e := range list {
			if e == email {
				return true
			}
		}
	}
	return false
}

func (f *fakeWebStorage) GetFolders(email string) []*common.Folder {
	return []*common.Folder{
		{Name: common.Inbox},
		{Name: common.Sent},
		{Name: common.Trash},
		{Name: common.Spam},
	}
}

func (f *fakeWebStorage) GetEmailStats(user, email, folder string) (*common.FolderStat, error) {
	if f.total != nil {
		return &common.FolderStat{Folder: folder, Total: *f.total}, nil
	}
	return &common.FolderStat{Folder: folder, Total: 2, Unread: 1}, nil
}

func (f *fakeWebStorage) GetMailList(user, email, folder string, frame *common.Frame) ([]*common.MailMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frame = frame
	var list []*common.MailMetadata
	for _, m := range f.mails {
		if m.Email == email && m.Folder == folder {
			list = append(list, m)
		}
	}
	return list, nil
}

func (f *fakeWebStorage) ReadMail(user, id string, key *mailcrypt.AccountKey) (*common.MailMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.mails[id]
	if !ok {
		return nil, errors.New("not found")
	}
	if f.sealed[id] && (key == nil || key != f.key) {
		locked := &common.MailMetadata{Id: m.Id, Email: m.Email, Folder: m.Folder, Read: m.Read, Mail: &common.Mail{Header: m.Mail.Header,
			Body: &common.MailBody{Attachments: m.Mail.Body.Attachments}}}
		return locked, common.ErrMailLocked
	}
	return m, nil
}

type fakeFile struct{ *strings.Reader }

func (fakeFile) Close() error { return nil }

func (f *fakeWebStorage) OpenAttachment(user, id string, key *mailcrypt.AccountKey) (*db.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.attachments[user+":"+id] {
		return nil, os.ErrNotExist
	}
	if f.sealed[id] && (key == nil || key != f.key) {
		return nil, common.ErrMailLocked
	}
	return &db.Attachment{ReadSeekCloser: fakeFile{strings.NewReader("attachment-data")}, Sealed: f.sealed[id]}, nil
}

func (f *fakeWebStorage) OpenKeys(user, password string) (*mailcrypt.AccountKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key, f.keyErr
}

func (f *fakeWebStorage) Encryption(user string) ([]common.MailboxEncryption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.encryption, f.encryptionErr
}

// call records an action of the settings, all of them return the same.
func (f *fakeWebStorage) call(password string, arguments ...any) (string, *mailcrypt.AccountKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprint(arguments...))
	if password != f.password {
		return "", nil, common.ErrWrongPassword
	}
	if f.actionErr != nil {
		return "", nil, f.actionErr
	}
	return f.recovery, f.key, nil
}

func (f *fakeWebStorage) SetEncryption(user, password, email string, on bool) (string, *mailcrypt.AccountKey, error) {
	return f.call(password, "set ", user, " ", email, " ", on)
}

func (f *fakeWebStorage) NewRecoveryKey(user, password string) (string, error) {
	recovery, _, err := f.call(password, "recovery ", user)
	return recovery, err
}

func (f *fakeWebStorage) RecoverKeys(user, password, recovery string) (*mailcrypt.AccountKey, error) {
	_, key, err := f.call(password, "unlock ", user, " ", recovery)
	return key, err
}

func (f *fakeWebStorage) ResumeConversions(user string, key *mailcrypt.AccountKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key != nil {
		f.resumed = append(f.resumed, user)
	}
}

func (f *fakeWebStorage) SaveMail(email, folder string, m *common.Mail, read bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedMails = append(f.savedMails, m)
	return nil
}

func (f *fakeWebStorage) SetRead(user, id string, read bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readMarks[id] = read
	return nil
}

func (f *fakeWebStorage) UpdateMail(user, id string, mailMap any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updatedMap = mailMap
	return nil
}

func (f *fakeWebStorage) DeleteMail(user, mailId string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedIDs = append(f.deletedIDs, mailId)
	return nil
}

func (f *fakeWebStorage) RegisterNotifier(notifier common.Notifier) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifier = notifier
}

type fakeWebAuth struct {
	loggedOutOthers []string // "<user> <token>"
	logoutOthersErr error
	checkErr        error
	checks          int
	mu              sync.Mutex
	passwords       map[string]string
	tokens          map[string]string
	privileges      map[string]int
}

const fakePassword = "secret"

func newFakeWebAuth() *fakeWebAuth {
	return &fakeWebAuth{
		passwords:  map[string]string{"alice@example.com": fakePassword},
		tokens:     map[string]string{"alice@example.com": "tok-alice"},
		privileges: map[string]int{"alice@example.com": 0},
	}
}

func (a *fakeWebAuth) CheckUser(user, password string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pw, ok := a.passwords[user]; ok && pw == password {
		return nil
	}
	return errors.New("invalid user or password")
}

func (a *fakeWebAuth) Login(user, password string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pw, ok := a.passwords[user]; ok && pw == password {
		tok := "tok-" + user
		a.tokens[user] = tok
		return tok, true
	}
	return "", false
}

func (a *fakeWebAuth) Logout(user, token string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.tokens, user)
	return nil
}

func (a *fakeWebAuth) Verify(user, token string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return token != "" && a.tokens[user] == token
}

func (a *fakeWebAuth) Check(user, token string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checks++
	return token != "" && a.tokens[user] == token, a.checkErr
}

func (a *fakeWebAuth) LogoutOthers(user, token string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loggedOutOthers = append(a.loggedOutOthers, user+" "+token)
	return a.logoutOthersErr
}

func (a *fakeWebAuth) CheckPrivileges(user string, privilege int) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.privileges[user]&privilege != 0, nil
}

type fakeScanner struct {
	reconfigured int
}

func (fs *fakeScanner) Reconfigure() {
	fs.reconfigured++
}

func newTestServer(t *testing.T, regEnabled bool) (*Server, *fakeWebStorage, *fakeWebAuth, *fakeScanner, string) {
	t.Helper()
	attachDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(attachDir, "att1"), []byte("attachment-data"), 0644); err != nil {
		t.Fatal(err)
	}

	st := newFakeWebStorage()
	au := newFakeWebAuth()
	sc := &fakeScanner{}
	cfg := &config.GostfixConfig{
		WebPort:             "0",
		MyDomain:            "example.com",
		AttachmentsPath:     attachDir,
		RegistrationEnabled: regEnabled,
	}

	srv, err := NewServerWithDeps(ServerDeps{
		Config:        cfg,
		Storage:       st,
		Authenticator: au,
		Scanner:       sc,
		TemplatesDir:  "templates",
		StaticDir:     ".",
		SessionKey:    []byte("01234567890123456789012345678901"),
	})
	if err != nil {
		t.Fatalf("NewServerWithDeps: %v", err)
	}
	return srv, st, au, sc, attachDir
}

func loginCookies(t *testing.T, srv *Server, user, password string) []*http.Cookie {
	t.Helper()
	form := url.Values{"user": {user}, "password": {password}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login status = %d, want 303", rec.Code)
	}
	return rec.Result().Cookies()
}

func TestTemplaterErrorOnMissingDir(t *testing.T) {
	if _, err := NewTemplater(filepath.Join(t.TempDir(), "does-not-exist"), "."); err == nil {
		t.Error("NewTemplater on missing dir should return error")
	}
}

func TestWebAuthAndRegistrationFlows(t *testing.T) {
	srv, _, au, sc, _ := newTestServer(t, false)

	// Root redirects to /m/0
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/m/0" {
		t.Errorf("GET / = %d (%s)", rec.Code, rec.Header().Get("Location"))
	}

	// Unauthenticated /m/0 redirects to /login
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/m/0", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("unauth GET /m/0 = %d (%s)", rec.Code, rec.Header().Get("Location"))
	}

	// Unauthenticated /settings returns 401
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unauth GET /settings = %d, want 401", rec.Code)
	}

	// Registration disabled -> 501
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/register", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Errorf("disabled GET /register = %d, want 501", rec.Code)
	}

	// Login page renders
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "login") {
		t.Errorf("GET /login = %d", rec.Code)
	}

	// Login -> logout
	cookies := loginCookies(t, srv, "alice@example.com", "secret")
	req := httptest.NewRequest(http.MethodGet, "/logout", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("GET /logout = %d (%s)", rec.Code, rec.Header().Get("Location"))
	}

	// Registration enabled flow
	srvReg, _, auReg, scReg, _ := newTestServer(t, true)
	auReg.passwords["newuser@example.com"] = "new-password"

	// checkEmail available vs existing
	rec = httptest.NewRecorder()
	srvReg.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/checkEmail?user=newuser", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("checkEmail available = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	srvReg.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/checkEmail?user=alice", nil))
	if rec.Code != http.StatusNotAcceptable {
		t.Errorf("checkEmail existing = %d, want 406", rec.Code)
	}

	form := url.Values{
		"user":     {"newuser"},
		"password": {"new-password"},
		"fullName": {"New User"},
	}
	req = httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srvReg.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("POST /register = %d, want 303", rec.Code)
	}
	if scReg.reconfigured != 1 {
		t.Errorf("scanner.Reconfigure count = %d, want 1", scReg.reconfigured)
	}
	_ = au
	_ = sc
}

func TestWebMailboxMailSettingsAdminAndAttachments(t *testing.T) {
	srv, st, au, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, "alice@example.com", "secret")

	doReq := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		var body *strings.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, body)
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

	// Mailbox index
	if rec := doReq(http.MethodGet, "/m/0", nil); rec.Code != http.StatusOK {
		t.Errorf("GET /m/0 = %d, want 200", rec.Code)
	}
	// Out-of-range mailbox redirects to /m/0
	if rec := doReq(http.MethodGet, "/m/99", nil); rec.Code != http.StatusSeeOther {
		t.Errorf("GET /m/99 = %d, want 303", rec.Code)
	}

	// Folders JSON
	rec := doReq(http.MethodGet, "/m/0/folders", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /m/0/folders = %d", rec.Code)
	}
	var foldersResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &foldersResp); err != nil {
		t.Fatalf("invalid folders JSON: %v", err)
	}

	// Folder stat JSON
	rec = doReq(http.MethodGet, "/m/0/folderStat?folder=Inbox", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Errorf("GET /m/0/folderStat = %d %s", rec.Code, rec.Body.String())
	}

	// Status line
	rec = doReq(http.MethodGet, "/m/0/statusLine", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alice Smith") {
		t.Errorf("GET /m/0/statusLine = %d", rec.Code)
	}

	// Mail list JSON
	rec = doReq(http.MethodGet, "/m/0/mailList?folder=Inbox&page=0", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Errorf("GET /m/0/mailList = %d %s", rec.Code, rec.Body.String())
	}

	// Send new mail with injected MailSender
	var sentTo []string
	var sentRaw string
	srv.mailSender = func(host, user, token, from string, to []string, rawMessage string) error {
		sentTo = to
		sentRaw = rawMessage
		return nil
	}
	rec = doReq(http.MethodPost, "/m/0/sendNewMail", url.Values{
		"to":      {" bob@example.com , carol@example.com "},
		"subject": {"Greetings"},
		"body":    {"Hello there"},
	})
	if rec.Code != http.StatusOK {
		t.Errorf("POST /m/0/sendNewMail = %d", rec.Code)
	}
	if len(sentTo) != 2 || sentTo[0] != "bob@example.com" || sentTo[1] != "carol@example.com" {
		t.Errorf("sentTo = %v, want [bob@example.com carol@example.com]", sentTo)
	}
	if !strings.Contains(sentRaw, "Greetings") || len(st.savedMails) != 1 {
		t.Errorf("mail not formatted or saved properly: saved=%d", len(st.savedMails))
	}

	// Mail details (plain & HTML)
	rec = doReq(http.MethodGet, "/mail/m1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Line 1\nLine 2") {
		t.Errorf("GET /mail/m1 = %d", rec.Code)
	}
	if !st.readMarks["m1"] {
		t.Error("GET /mail/m1 should mark mail as read")
	}
	rec = doReq(http.MethodGet, "/mail/m2", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<head>") {
		t.Errorf("GET /mail/m2 = %d, its HTML has to stay in the attribute of the frame", rec.Code)
	}

	// Mail PATCH (read & trash) and invalid empty PATCH
	if rec := doReq(http.MethodPatch, "/mail/m1", url.Values{}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty PATCH /mail/m1 = %d, want 400", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/mail/m1", url.Values{"read": {"false"}, "trash": {"true"}}); rec.Code != http.StatusOK {
		t.Errorf("PATCH /mail/m1 = %d, want 200", rec.Code)
	}

	// Mail DELETE
	if rec := doReq(http.MethodDelete, "/mail/m1", nil); rec.Code != http.StatusOK {
		t.Errorf("DELETE /mail/m1 = %d, want 200", rec.Code)
	}
	if len(st.deletedIDs) != 1 || st.deletedIDs[0] != "m1" {
		t.Errorf("deletedIDs = %v", st.deletedIDs)
	}

	// Attachment download
	if rec := doReq(http.MethodGet, "/attachment/att1", nil); rec.Code != http.StatusOK || rec.Body.String() != "attachment-data" {
		t.Errorf("GET /attachment/att1 = %d %q", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/attachment/missing", nil); rec.Code != http.StatusNotFound {
		t.Errorf("GET /attachment/missing = %d, want 404", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/attachment/att1", nil); rec.Code != http.StatusNotImplemented {
		t.Errorf("POST /attachment/att1 = %d, want 501", rec.Code)
	}

	// Settings GET & PATCH
	if rec := doReq(http.MethodGet, "/settings", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alice Smith") {
		t.Errorf("GET /settings = %d", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/settings", url.Values{"oldPassword": {"wrong"}, "fullName": {"New Name"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("PATCH /settings wrong password = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/settings", url.Values{"oldPassword": {"secret"}, "fullName": {"Alice Updated"}}); rec.Code != http.StatusOK {
		t.Errorf("PATCH /settings valid = %d, want 200", rec.Code)
	}
	if st.users["alice@example.com"].FullName != "Alice Updated" {
		t.Errorf("FullName not updated: %q", st.users["alice@example.com"].FullName)
	}

	// Admin zone: unauthorized first, then granted -> 501
	if rec := doReq(http.MethodGet, "/admin", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("non-admin GET /admin = %d, want 401", rec.Code)
	}
	au.privileges["alice@example.com"] = auth.AdminPrivilege
	if rec := doReq(http.MethodGet, "/admin", nil); rec.Code != http.StatusNotImplemented {
		t.Errorf("admin GET /admin = %d, want 501", rec.Code)
	}
}

func TestWebNotifierWebSocket(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Log in via HTTP to get session cookies
	form := url.Values{"user": {"alice@example.com"}, "password": {"secret"}}
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.PostForm(ts.URL+"/login", form)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	resp.Body.Close()

	headers := http.Header{}
	for _, c := range resp.Cookies() {
		headers.Add("Cookie", c.String())
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/m/0/notifierSubscribe"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer conn.Close()

	// Wait briefly for registration
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if sockets(srv, "alice@example.com") > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Trigger stats notification
	st.notifier.NotifyMaiboxUpdate("alice@example.com", []*common.FolderStat{{Folder: common.Inbox, Total: 5, Unread: 2}})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read stats ws message: %v", err)
	}
	if !strings.Contains(string(msg), `"type":"stats"`) || !strings.Contains(string(msg), `"total":5`) {
		t.Errorf("unexpected stats ws message: %s", string(msg))
	}

	// Trigger new mail notification
	st.notifier.NotifyNewMail("alice@example.com", common.MailMetadata{
		Id:     "m99",
		Folder: common.Inbox,
		Mail: &common.Mail{
			Header: &common.MailHeader{From: "bob@example.com", Subject: "LivePush"},
			Body:   &common.MailBody{PlainText: "body"},
		},
	})
	_, msg, err = conn.ReadMessage()
	if err != nil {
		t.Fatalf("read mail ws message: %v", err)
	}
	if !strings.Contains(string(msg), `"type":"mail"`) || !strings.Contains(string(msg), "LivePush") {
		t.Errorf("unexpected mail ws message: %s", string(msg))
	}
}
