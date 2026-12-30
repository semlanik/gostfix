/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gostfix/auth"
	"gostfix/common"
	"gostfix/config"
	"gostfix/db"
	"gostfix/mailcrypt"
)

type fakeWebStorage struct {
	mu          sync.Mutex
	users       map[string]*common.UserInfo
	emails      map[string][]string
	mails       map[string]*common.MailMetadata
	attachments map[string]bool
	files       map[string]string // contents of attachments, others have "attachment-data"
	notifier    common.Notifier
	savedMails  []*common.Mail
	savedIn     []string // "<address> <folder> <read>"
	updatedMap  any
	deletedIDs  []string
	emptied     []string // "<user> <mailbox> <scope>"
	trashed     common.EmptiedTrash
	trashTotal  int
	emptyErr    error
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
	total         *uint32             // of all folders, nil: 2
	receiveOnly   map[string][]string // by user
	sendingErr    error
	frame         *common.Frame
	search        *fakeSearch // the last one
	found         *common.FoundMails
	searchErr     error
}

type fakeSearch struct {
	user, email, folder string
	all                 bool
	words               []string
	page, size          int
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
		receiveOnly: map[string][]string{},
	}
}

func (f *fakeWebStorage) ReceiveOnly(user string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.receiveOnly[user]), f.sendingErr
}

func (f *fakeWebStorage) SetSending(user, email string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendingErr != nil {
		return f.sendingErr
	}
	if !slices.Contains(f.emails[user], email) {
		return common.ErrUnknownMailbox
	}
	list := slices.DeleteFunc(slices.Clone(f.receiveOnly[user]), func(e string) bool { return e == email })
	if !on {
		list = append(list, email)
	}
	f.receiveOnly[user] = list
	return nil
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
	if f.actionErr != nil {
		return f.actionErr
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

func (f *fakeWebStorage) SearchMails(_ context.Context, user, email, folder string, all bool, words []string, page, pageSize int) (*common.FoundMails, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.search = &fakeSearch{user, email, folder, all, words, page, pageSize}
	return f.found, f.searchErr
}

func (f *fakeWebStorage) ReadMail(user, id string, key *mailcrypt.AccountKey) (*common.MailMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.mails[id]
	if !ok || m.User != user {
		return nil, common.ErrMailNotFound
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
	content, ok := f.files[id]
	if !ok {
		content = "attachment-data"
	}
	return &db.Attachment{ReadSeekCloser: fakeFile{strings.NewReader(content)}, Sealed: f.sealed[id]}, nil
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
	f.savedIn = append(f.savedIn, fmt.Sprint(email, " ", folder, " ", read))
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
	if m, ok := f.mails[id]; !ok || m.User != user {
		return common.ErrMailNotFound
	}
	f.updatedMap = mailMap
	return nil
}

func (f *fakeWebStorage) DeleteMail(user, mailId string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.mails[mailId]; !ok || m.User != user {
		return common.ErrMailNotFound
	} else if !m.Trash {
		return common.ErrMailNotInTrash
	}
	f.deletedIDs = append(f.deletedIDs, mailId)
	return nil
}

func (f *fakeWebStorage) TrashScope(user, email string) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.trashTotal, "scope of " + user + " " + email, f.emptyErr
}

func (f *fakeWebStorage) EmptyTrash(user, email, scope string) (common.EmptiedTrash, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emptied = append(f.emptied, user+" "+email+" "+scope)
	return f.trashed, f.emptyErr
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
	verifies        int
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
	a.checks++
	a.verifies++
	return a.checkErr == nil && token != "" && a.tokens[user] == token
}

func (a *fakeWebAuth) Extend(user, token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.verifies++
}

func (a *fakeWebAuth) Check(user, token string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checks++
	return a.checkErr == nil && token != "" && a.tokens[user] == token, a.checkErr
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

func TestPages(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for _, page := range []struct {
		path, location string
		code           int
	}{
		{"/m/0", "", http.StatusOK},
		{"/m/1", "", http.StatusOK},
		{"/m/99", "/m/0", http.StatusSeeOther},
		{"/m/-1", "/m/0", http.StatusSeeOther},
		{"/m/x", "/m/0", http.StatusSeeOther},
		{"/m", "/m/0", http.StatusSeeOther},
		{"/settings", "", http.StatusOK},
		{"/admin", "", http.StatusUnauthorized},
	} {
		rec := request(srv, http.MethodGet, page.path, nil, cookies)
		if rec.Code != page.code || rec.Header().Get("Location") != page.location {
			t.Errorf("%s: %d, %q", page.path, rec.Code, rec.Header().Get("Location"))
		}
	}
	au.privileges[alice] = auth.AdminPrivilege
	if rec := request(srv, http.MethodGet, "/admin", nil, cookies); rec.Code != http.StatusNotImplemented {
		t.Errorf("/admin of an administrator: %d", rec.Code)
	}
}
