package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const loginFailed = "Unable to sign in. Check your email and password."

// In the head there is no body yet that could get the toast.
var loginToast = regexp.MustCompile(`(?s)<script>[^<]*ready\([^<]*showToast\(Severity\.Critical,\s*['"]` + regexp.QuoteMeta(loginFailed) + `['"]\)[^<]*</script>`)

func TestFailedLoginTellsIt(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)

	rec := request(srv, http.MethodGet, "/login", nil, nil)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /login: status %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, loginFailed) || strings.Contains(body, "showToast(") {
		t.Errorf("GET /login: contains the failure message")
	}

	tests := []struct {
		name     string
		user     string
		password string
	}{
		{"wrong password", alice, "wrong-secret-1"},
		{"unknown user", "nobody-here@example.com", fakePassword},
		{"script user", "</script><script>alert(1)</script>", "wrong-secret-1"},
	}
	var firstBody string
	for i, tt := range tests {
		form := url.Values{"user": {tt.user}, "password": {tt.password}}
		rec := request(srv, http.MethodPost, "/login", form, nil)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", tt.name, rec.Code)
		}
		if count := strings.Count(body, loginFailed); count != 1 {
			t.Errorf("%s: failure message occurs %d times", tt.name, count)
		}
		if !loginToast.MatchString(body) {
			t.Errorf("%s: no critical toast when the page is ready", tt.name)
		}
		if strings.Contains(body, tt.user) || strings.Contains(body, tt.password) {
			t.Errorf("%s: response contains entered credentials", tt.name)
		}
		if i == 0 {
			firstBody = body
		} else if body != firstBody {
			t.Errorf("%s: response body differs from the first refused login", tt.name)
		}
	}
}

func TestGoodLoginAfterAFailedOne(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	request(srv, http.MethodPost, "/login", url.Values{
		"user": {alice}, "password": {"wrong-secret-1"},
	}, nil)

	rec := request(srv, http.MethodPost, "/login", url.Values{
		"user": {alice}, "password": {fakePassword},
	}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("good login: status %d", rec.Code)
	}
	if location := rec.Header().Get("Location"); location != "/m/0" {
		t.Errorf("good login: Location %q", location)
	}
	if strings.Contains(rec.Body.String(), loginFailed) {
		t.Errorf("good login: contains the failure message")
	}
}

func TestPagesThatShowToasts(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	for _, tt := range []struct {
		name string
		path string
	}{
		{"login", "/login"},
		{"register", "/register"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := request(srv, http.MethodGet, tt.path, nil, nil)
			if !strings.Contains(rec.Body.String(), `src="/js/notifications.js?v=`) {
				t.Errorf("%s: notifications script is missing", tt.name)
			}
		})
	}
}

func TestFailedLoginEndsTheSession(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	rec := request(srv, http.MethodPost, "/login", url.Values{
		"user": {alice}, "password": {"wrong-secret-1"},
	}, cookies)

	if srv.authenticator.Verify(alice, "tok-"+alice) {
		t.Errorf("failed login: session token is still valid")
	}
	answerCookies := rec.Result().Cookies()
	if len(answerCookies) != 1 {
		t.Fatalf("failed login: got %d cookies, want 1", len(answerCookies))
	}
	user, token := srv.extractAuth(nil, newRequest(http.MethodGet, "/", nil, answerCookies))
	if user != "" || token != "" {
		t.Errorf("failed login: extracted user %q and token %q", user, token)
	}
}
