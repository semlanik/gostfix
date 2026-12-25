package web

import (
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"gostfix/common"

	"github.com/gorilla/websocket"
)

const alice = "alice@example.com"

func sockets(srv *Server, email string) int {
	srv.notifier.mu.Lock()
	defer srv.notifier.mu.Unlock()
	return len(srv.notifier.notifiers[email])
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

// openPage connects like index.js does.
func openPage(t *testing.T, srv *Server, address string, cookies []*http.Cookie) *websocket.Conn {
	t.Helper()
	header := http.Header{}
	for _, c := range cookies {
		header.Add("Cookie", c.Name+"="+c.Value)
	}
	before := sockets(srv, alice)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(address, "http")+"/m/0/notifierSubscribe", header)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	eventually(t, "the socket is registered", func() bool { return sockets(srv, alice) > before })
	return conn
}

func getsNotification(srv *Server, conn *websocket.Conn) error {
	srv.notifier.NotifyMaiboxUpdate(alice, []*common.FolderStat{{Folder: common.Inbox}})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := conn.ReadMessage()
	return err
}

func isClosed(conn *websocket.Conn) bool {
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := conn.ReadMessage()
	var timeout interface{ Timeout() bool }
	return err != nil && !(errors.As(err, &timeout) && timeout.Timeout())
}

func TestNotifierSeveralPages(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	cookies := loginCookies(t, srv, alice, fakePassword)
	a, b := openPage(t, srv, ts.URL, cookies), openPage(t, srv, ts.URL, cookies)
	for _, conn := range []*websocket.Conn{a, b} {
		if err := getsNotification(srv, conn); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	eventually(t, "the closed page is removed", func() bool { return sockets(srv, alice) == 1 })
	if err := getsNotification(srv, b); err != nil {
		t.Errorf("the other page gets nothing: %v", err)
	}
}

func TestNotifierEndsWithSession(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, srv *Server, au *fakeWebAuth, cookies []*http.Cookie){
		"logout": func(t *testing.T, srv *Server, _ *fakeWebAuth, cookies []*http.Cookie) {
			request(srv, http.MethodGet, "/logout", nil, cookies)
		},
		"expired": func(_ *testing.T, _ *Server, au *fakeWebAuth, _ []*http.Cookie) {
			au.mu.Lock()
			defer au.mu.Unlock()
			delete(au.tokens, alice)
		},
		"server stops": func(_ *testing.T, srv *Server, _ *fakeWebAuth, _ []*http.Cookie) { srv.Stop() },
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, au, _, _ := newTestServer(t, false)
			if name == "expired" { // the others don't wait for it
				srv.notifier.ping = 20 * time.Millisecond
			}
			ts := httptest.NewServer(srv)
			defer ts.Close()
			cookies := loginCookies(t, srv, alice, fakePassword)
			conn := openPage(t, srv, ts.URL, cookies)
			end(t, srv, au, cookies)
			if !isClosed(conn) {
				t.Error("the socket stays open")
			}
			eventually(t, "the socket is removed", func() bool { return sockets(srv, alice) == 0 })
		})
	}
}

// An unavailable database must not close the sockets of everybody.
func TestNotifierStaysWithoutDatabase(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	srv.notifier.ping = 200 * time.Millisecond // a slow computer has to answer in time
	ts := httptest.NewServer(srv)
	defer ts.Close()
	conn := openPage(t, srv, ts.URL, loginCookies(t, srv, alice, fakePassword))
	au.mu.Lock()
	au.checkErr = errors.New("no database")
	delete(au.tokens, alice)
	au.mu.Unlock()
	go func() { // answers the pings
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	eventually(t, "the session is checked several times", func() bool {
		au.mu.Lock()
		defer au.mu.Unlock()
		return au.checks >= 3
	})
	if sockets(srv, alice) != 1 {
		t.Error("the socket was closed")
	}
}

func TestNotifierWithoutAnswers(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	srv.notifier.ping = 20 * time.Millisecond
	ts := httptest.NewServer(srv)
	defer ts.Close()
	openPage(t, srv, ts.URL, loginCookies(t, srv, alice, fakePassword)) // never reads, so no pong
	eventually(t, "the dead socket is removed", func() bool { return sockets(srv, alice) == 0 })
}

func TestNotifierReadLimitAndStop(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	cookies := loginCookies(t, srv, alice, fakePassword)
	conn := openPage(t, srv, ts.URL, cookies)
	if err := conn.WriteMessage(websocket.TextMessage, make([]byte, 2*socketReadLimit)); err != nil {
		t.Fatal(err)
	}
	if !isClosed(conn) {
		t.Error("a big message is accepted")
	}
	srv.Stop()
	eventually(t, "the notifier is closed", srv.notifier.isClosed)
	if rec := request(srv, http.MethodGet, "/m/0/notifierSubscribe", nil, cookies); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a new socket after the end: %d", rec.Code)
	}
}

// A new password ends the other sessions, not the one that changed it.
func TestNewPasswordEndsOtherSessions(t *testing.T) {
	change := func(srv *Server, cookies []*http.Cookie, password string) int {
		return request(srv, http.MethodPatch, "/settings",
			url.Values{"oldPassword": {fakePassword}, "password": {password}, "fullName": {"Alice"}}, cookies).Code
	}
	srv, _, au, _, _ := newTestServer(t, false)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	cookies := loginCookies(t, srv, alice, fakePassword)
	own := openPage(t, srv, ts.URL, cookies)
	srv.keys.touch(alice, "other")
	other := &websocketChannel{user: alice, token: "other", connection: openPage(t, srv, ts.URL, cookies), done: make(chan struct{})}
	srv.notifier.add(alice, other)

	if code := change(srv, cookies, ""); code != http.StatusOK || len(au.loggedOutOthers) != 0 {
		t.Errorf("only the name: %d, %q", code, au.loggedOutOthers)
	}
	if code := change(srv, cookies, "new-password"); code != http.StatusOK {
		t.Errorf("new password: %d", code)
	}
	if len(au.loggedOutOthers) != 1 || au.loggedOutOthers[0] != alice+" tok-"+alice {
		t.Errorf("signed out: %q", au.loggedOutOthers)
	}
	select {
	case <-other.done:
	default:
		t.Error("the page of the other session is open")
	}
	if err := getsNotification(srv, own); err != nil {
		t.Errorf("the own page: %v", err)
	}
	srv.keys.mu.Lock()
	sessions := slices.Collect(maps.Keys(srv.keys.users[alice].sessions))
	srv.keys.mu.Unlock()
	if len(sessions) != 1 || sessions[0] != "tok-"+alice {
		t.Errorf("%q have the keys", sessions)
	}

	au.logoutOthersErr = errors.New("no database")
	if code := change(srv, cookies, "new-password"); code != http.StatusInternalServerError {
		t.Errorf("the failure isn't reported: %d", code)
	}
}
