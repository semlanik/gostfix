package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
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

func TestMethods(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for path, methods := range map[string][]string{
		"/m/0":      {http.MethodPost, http.MethodPut},
		"/settings": {http.MethodPost, http.MethodPatch, http.MethodDelete},
	} {
		for _, method := range methods {
			if rec := request(srv, method, path, nil, cookies); rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d", method, path, rec.Code)
			}
		}
	}
	if rec := request(srv, http.MethodPut, "/register", nil, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT /register: %d", rec.Code)
	}
}

// Scripts of an old page may still ask for them, other programs too.
func TestOldAddressesAreGone(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, true)
	sent := sender(srv, nil)
	cookies := loginCookies(t, srv, alice, fakePassword)
	form := url.Values{"to": {"bob@example.net"}, "read": {"true"}, "user": {"carol"}, "oldPassword": {fakePassword}, "password": {fakePassword}, "fullName": {"Eve"}, "action": {"on"}}
	for _, old := range []struct{ method, path string }{
		{http.MethodPost, "/m/0/folders"}, {http.MethodPost, "/m/0/folderStat"}, {http.MethodPost, "/m/0/statusLine"},
		{http.MethodPost, "/m/0/mailList"}, {http.MethodPost, "/m/0/sendNewMail"}, {http.MethodGet, "/m/0/notifierSubscribe"},
		{http.MethodGet, "/mail/m1"}, {http.MethodPatch, "/mail/m1"}, {http.MethodDelete, "/mail/m1"}, {http.MethodGet, "/attachment/att1"},
		{http.MethodGet, "/settings/encryption"}, {http.MethodPost, "/settings/encryption"}, {http.MethodPatch, "/settings"},
		{http.MethodPost, "/checkEmail"}, {http.MethodPost, "/s"}, {http.MethodGet, "/other"},
	} {
		rec := request(srv, old.method, old.path, form, cookies)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", old.method, old.path, rec.Code)
		}
	}
	if len(*sent)+len(st.calls)+len(st.readMarks)+len(st.deletedIDs) != 0 || st.updatedMap != nil || st.frame != nil || st.users[alice].FullName != "Alice Smith" {
		t.Error("one of them still does something")
	}
}

func TestRequestLimits(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	if h := srv.httpServer; h.ReadHeaderTimeout <= 0 || h.ReadTimeout <= 0 || h.IdleTimeout <= 0 || h.MaxHeaderBytes <= 0 {
		t.Errorf("%+v", h)
	}
	big := strings.Repeat("x", maxBody)
	for _, path := range []string{"/login", "/register"} {
		if rec := request(srv, http.MethodPost, path, url.Values{"user": {big}}, nil); rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d", path, rec.Code)
		}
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
		"/m/0": "no-store", "/settings": "no-store", "/js/index.js": "no-cache",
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
	for _, code := range []int{http.StatusOK, http.StatusMethodNotAllowed} { // an answer and an error of the API
		r := webRequest("/gostfix.v1.MailService/GetAccount", bytes.NewReader(make([]byte, 5)), cookies)
		if code != http.StatusOK {
			r.Method = http.MethodGet
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if h := rec.Header(); rec.Code != code || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("API: %d, %v", rec.Code, h)
		}
	}
	if strings.Contains(contentPolicy, "ws:") {
		t.Error("the pages may open WebSockets")
	}
	for _, path := range []string{"/js/", "/js", "/css/", "/assets/", "/assets"} {
		if rec := request(srv, http.MethodGet, path, nil, cookies); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d\n%.200s", path, rec.Code, rec.Body)
		}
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
