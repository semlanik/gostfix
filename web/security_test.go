package web

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"
)

func newRequest(method, path string, form url.Values, cookies []*http.Cookie) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

func request(srv *Server, method, path string, form url.Values, cookies []*http.Cookie) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, newRequest(method, path, form, cookies))
	return rec
}

func TestSessionCookie(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	form := url.Values{"user": {alice}, "password": {fakePassword}}
	for name, tt := range map[string]struct {
		prepare func(r *http.Request)
		secure  bool
	}{
		"plain":        {func(*http.Request) {}, false},
		"TLS":          {func(r *http.Request) { r.TLS = &tls.ConnectionState{} }, true},
		"behind nginx": {func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, true},
		"plain again":  {func(*http.Request) {}, false},
	} {
		req := newRequest(http.MethodPost, "/login", form, nil)
		tt.prepare(req)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		cookies := rec.Result().Cookies()
		if rec.Code != http.StatusSeeOther || len(cookies) != 1 {
			t.Fatalf("%s: %d, %v", name, rec.Code, cookies)
		}
		c := cookies[0]
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Secure != tt.secure {
			t.Errorf("%s: %+v", name, c)
		}
		if user, token := srv.extractAuth(nil, newRequest(http.MethodGet, "/", nil, cookies)); user != alice || token == "" {
			t.Errorf("%s: read back %q %q", name, user, token)
		}
	}
}

// The signed cookie of the older version had the token as readable text.
func TestSessionCookieIsEncrypted(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	value := loginCookies(t, srv, alice, fakePassword)[0].Value
	outer, err := base64.URLEncoding.DecodeString(value) // date|data|signature
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.URLEncoding.DecodeString(strings.Split(string(outer), "|")[1])
	if err != nil || len(data) == 0 {
		t.Fatalf("%q, %v", data, err)
	}
	if strings.Contains(string(data), "tok-") || strings.Contains(string(data), "alice") {
		t.Errorf("readable: %q", data)
	}
}

func TestOtherWebsitesAreRefused(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	srv.mailSender = func(string, string, string, string, []string, string) error { return nil }
	cookies := loginCookies(t, srv, alice, fakePassword)
	form := url.Values{"to": {"bob@example.net"}, "subject": {"s"}, "body": {"b"}}
	for name, tt := range map[string]struct {
		header map[string]string
		want   int
	}{
		"own page":        {map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		"no browser":      {nil, http.StatusOK},
		"another website": {map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		"old browser":     {map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
	} {
		req := newRequest(http.MethodPost, "/m/0/sendNewMail", form, cookies)
		for key, value := range tt.header {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s: %d, want %d", name, rec.Code, tt.want)
		}
	}
	if len(st.savedMails) != 2 {
		t.Errorf("%d mails were sent", len(st.savedMails))
	}
}

func TestMethods(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, true)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/m/0/sendNewMail?to=bob@example.net"},
		{http.MethodPut, "/mail/m1"},
		{http.MethodPost, "/mail/m1"},
		{http.MethodPost, "/settings"},
		{http.MethodDelete, "/settings"},
		{http.MethodPut, "/settings/encryption"},
	} {
		if rec := request(srv, tt.method, tt.path, nil, cookies); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", tt.method, tt.path, rec.Code)
		}
	}
	if rec := request(srv, http.MethodPut, "/register", nil, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT /register: %d", rec.Code)
	}
	if len(st.savedMails) != 0 {
		t.Error("a mail was sent")
	}
}

func TestRequestLimits(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	if h := srv.httpServer; h.ReadHeaderTimeout <= 0 || h.ReadTimeout <= 0 || h.IdleTimeout <= 0 || h.MaxHeaderBytes <= 0 {
		t.Errorf("%+v", h)
	}
	sent := 0
	srv.mailSender = func(string, string, string, string, []string, string) error { sent++; return nil }
	cookies := loginCookies(t, srv, alice, fakePassword)
	big := strings.Repeat("x", maxBody)
	for _, tt := range []struct {
		method, path, field string
		want                int
	}{
		{http.MethodPost, "/login", "user", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/register", "user", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/checkEmail", "user", http.StatusRequestEntityTooLarge},
		{http.MethodPatch, "/settings", "fullName", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/settings/encryption", "action", http.StatusRequestEntityTooLarge},
		{http.MethodPatch, "/mail/m1", "read", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/m/0/mailList", "folder", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/m/0/sendNewMail", "body", http.StatusOK}, // a long mail
	} {
		if rec := request(srv, tt.method, tt.path, url.Values{tt.field: {big}, "to": {"bob@example.net"}}, cookies); rec.Code != tt.want {
			t.Errorf("%s: %d, want %d", tt.path, rec.Code, tt.want)
		}
	}
	form := url.Values{"to": {"bob@example.net"}, "body": {strings.Repeat("x", maxMailBody)}}
	if rec := request(srv, http.MethodPost, "/m/0/sendNewMail", form, cookies); rec.Code != http.StatusRequestEntityTooLarge || sent != 1 {
		t.Errorf("a huge mail: %d, %d sent", rec.Code, sent)
	}
	if rec := request(srv, http.MethodPost, "/login", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("an empty form: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("user=%zz"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	if srv.ServeHTTP(rec, req); rec.Code != http.StatusBadRequest {
		t.Errorf("a broken form: %d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for path, cache := range map[string]string{
		"/m/0": "no-store", "/m/0/mailList": "no-store", "/m/0/folders": "no-store",
		"/attachment/att1": "no-store", "/mail/m1": "no-store", "/js/index.js": "no-cache",
	} {
		rec := request(srv, http.MethodGet, path, nil, cookies)
		h := rec.Header()
		if rec.Code != http.StatusOK || h.Get("Cache-Control") != cache {
			t.Errorf("%s: %d, %q", path, rec.Code, h.Get("Cache-Control"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" || h.Get("Referrer-Policy") != "same-origin" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("%s: %v", path, h)
		}
	}
	for _, path := range []string{"/js/", "/js", "/css/", "/assets/", "/assets"} {
		if rec := request(srv, http.MethodGet, path, nil, cookies); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d\n%.200s", path, rec.Code, rec.Body)
		}
	}
}

func TestAttachmentIsNoPage(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	rec := request(srv, http.MethodGet, "/attachment/att1", nil, loginCookies(t, srv, alice, fakePassword))
	if h := rec.Header(); h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment" {
		t.Errorf("%v", h)
	}
}

func TestRegistrationRules(t *testing.T) {
	srv, st, _, sc, _ := newTestServer(t, true)
	register := func(user, password, name string) int {
		return request(srv, http.MethodPost, "/register", url.Values{"user": {user}, "password": {password}, "fullName": {name}}, nil).Code
	}
	for name, form := range map[string][3]string{
		"traversal":         {`"../x"`, "new-password", "Bob"},
		"slash":             {"a/b", "new-password", "Bob"},
		"tab":               {"\"a\\\tb\"", "new-password", "Bob"},
		"dots":              {"a..b", "new-password", "Bob"},
		"exists":            {"alice", "new-password", "Bob"},
		"short password":    {"bob", "1234567", "Bob"},
		"password too long": {"bob", strings.Repeat("ä", 37), "Bob"},
		"no name":           {"bob", "new-password", ""},
	} {
		if code := register(form[0], form[1], form[2]); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	if len(st.users) != 1 || sc.reconfigured != 0 {
		t.Errorf("created: %v", st.users)
	}
	if code := register("bob", strings.Repeat("x", 72), "Bob"); code != http.StatusSeeOther || len(st.users) != 2 {
		t.Errorf("a valid one: %d, %v", code, st.users)
	}

	page := request(srv, http.MethodGet, "/register", nil, nil).Body.String()
	if _, field, _ := strings.Cut(page, `id="passwordField"`); !strings.Contains(strings.SplitN(field, ">", 2)[0], `maxlength="72"`) {
		t.Error("the page doesn't allow passwords of 72 bytes")
	}
	for user, want := range map[string]int{"../x": http.StatusNotAcceptable, "a/b": http.StatusNotAcceptable, "nobody": http.StatusOK} {
		if rec := request(srv, http.MethodPost, "/checkEmail", url.Values{"user": {user}}, nil); rec.Code != want {
			t.Errorf("checkEmail %s: %d", user, rec.Code)
		}
	}

	cookies := loginCookies(t, srv, alice, fakePassword)
	for password, want := range map[string]int{"short": 400, strings.Repeat("x", 73): 400, "": 200, "new-password": 200} {
		form := url.Values{"oldPassword": {fakePassword}, "password": {password}, "fullName": {"Alice"}}
		if rec := request(srv, http.MethodPatch, "/settings", form, cookies); rec.Code != want {
			t.Errorf("settings with %q: %d", password, rec.Code)
		}
	}
}

func TestCheckEmailNeedsRegistration(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	for _, user := range []string{"alice", "nobody"} {
		if rec := request(srv, http.MethodPost, "/checkEmail", url.Values{"user": {user}}, nil); rec.Code != http.StatusNotImplemented {
			t.Errorf("%s: %d", user, rec.Code)
		}
	}
}

func TestMailCantLeaveItsFrame(t *testing.T) {
	const script = `<img src=x onerror="alert(1)"><script>alert(2)</script>`
	srv, st, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	show := func(folder string, body *common.MailBody) string {
		st.mails["x"] = &common.MailMetadata{Id: "x", Folder: folder, Mail: &common.Mail{Header: &common.MailHeader{Subject: script}, Body: body}}
		page := request(srv, http.MethodGet, "/mail/x", nil, cookies).Body.String()
		if strings.Contains(page, "<script") || strings.Contains(page, "onerror=\"") {
			t.Errorf("the mail is part of the page:\n%s", page)
		}
		_, frame, ok := strings.Cut(page, "<iframe ")
		if !ok || !strings.Contains(frame, `sandbox="allow-popups allow-popups-to-escape-sandbox"`) {
			t.Errorf("no sandbox:\n%s", page)
		}
		_, document, _ := strings.Cut(frame, `srcdoc="`)
		document, _, _ = strings.Cut(document, `"`)
		return html.UnescapeString(document)
	}
	if got := show(common.Inbox, &common.MailBody{RichText: script}); got != documentStart+script {
		t.Errorf("rich text: %q", got)
	}
	if got := show(common.Inbox, &common.MailBody{PlainText: script + "\n&amp;"}); strings.Contains(got, "<script") || !strings.Contains(got, "&amp;amp;") {
		t.Errorf("plain text: %q", got)
	}
	if got := show(common.Sent, &common.MailBody{PlainText: "A &amp; B &lt;b&gt;"}); !strings.Contains(got, "A &amp; B &lt;b&gt;</div>") {
		t.Errorf("a sent mail: %q", got)
	}
}

func TestPageIsLimited(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for _, tt := range []struct {
		total uint32
		page  string
		want  int32
	}{
		{0, "0", 0}, {0, "7", 0}, {50, "1", 0}, {51, "1", 50}, {51, "50000000", 50}, {51, "9223372036854775807", 50},
		{51, "-1", 0}, {51, "x", 0}, {4294967295, "50000000", 2147483600},
	} {
		st.total = &tt.total
		request(srv, http.MethodPost, "/m/0/mailList", url.Values{"folder": {common.Inbox}, "page": {tt.page}}, cookies)
		if st.frame.Skip != tt.want {
			t.Errorf("page %s of %d mails: skip %d, want %d", tt.page, tt.total, st.frame.Skip, tt.want)
		}
	}
}

func TestDownloadLimit(t *testing.T) {
	l := newDownloadLimit()
	soon := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	var releases []func()
	take := func(user string, want bool) {
		t.Helper()
		release, ok := l.acquire(soon(), user)
		if ok != want {
			t.Fatalf("%s: %v", user, ok)
		}
		if ok {
			releases = append(releases, release)
		}
	}
	for range downloadsPerUser {
		take("a", true)
	}
	take("a", false)
	for i := range downloadsAtOnce - downloadsPerUser {
		take(string(rune('b'+i)), true)
	}
	take("z", false)
	releases[0]()
	take("z", true)
	for _, release := range releases[1:] {
		release()
	}
	if len(l.all) != 0 || len(l.users) != 0 {
		t.Errorf("left: %d, %v", len(l.all), l.users)
	}
}

func TestSealedDownload(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.key, st.sealed["att1"] = new(mailcrypt.AccountKey), true
	cookies := loginCookies(t, srv, alice, fakePassword)
	req := newRequest(http.MethodGet, "/attachment/att1", nil, cookies)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	if srv.ServeHTTP(rec, req); rec.Code != http.StatusOK || rec.Body.String() != "attachment-data" {
		t.Errorf("a part: %d %q", rec.Code, rec.Body)
	}
	if len(srv.downloads.all) != 0 {
		t.Error("the slot is kept")
	}

	for range downloadsPerUser {
		if _, ok := srv.downloads.acquire(context.Background(), alice); !ok {
			t.Fatal("no slot")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, newRequest(http.MethodGet, "/attachment/att1", nil, cookies).WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("too many: %d %v", rec.Code, rec.Header())
	}
}

func TestLogoutCookie(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	req := newRequest(http.MethodPost, "/logout", nil, loginCookies(t, srv, alice, fakePassword))
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Errorf("%d, %+v", rec.Code, cookies)
	}
}

// Nobody has to sign in for these, so they don't read as much as a mail may have.
func TestBigRequestNeedsLogin(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	form := url.Values{"user": {alice}, "password": {strings.Repeat("x", 2*maxBody)}}
	for _, path := range []string{"/login/sendNewMail", "/register/sendNewMail", "/checkEmail/sendNewMail"} {
		if rec := request(srv, http.MethodPost, path, form, nil); rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}
