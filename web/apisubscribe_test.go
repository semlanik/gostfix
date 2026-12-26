package web

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

func notify(srv *Server, address, id string) {
	srv.notifier.NotifyNewMail(address, common.MailMetadata{Id: id, Folder: common.Inbox,
		Mail: &common.Mail{Header: &common.MailHeader{Subject: "New"}, Body: &common.MailBody{PlainText: "text"}}})
}

func wantMail(t *testing.T, stream grpc.ServerStreamingClient[apiv1.SubscribeResponse], id string) {
	t.Helper()
	m, err := next(stream)
	if err != nil || m.GetNewMail().GetId() != id {
		t.Errorf("%v, %v, want the mail %s", m, err, id)
	}
}

func noSubscribers(t *testing.T, srv *Server) {
	t.Helper()
	eventually(t, "no subscriber is left", func() bool { return openPages(srv, alice) == 0 })
}

func TestSubscribe(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	stream := subscribe(t, aliceClient(t, srv), alice)
	notify(srv, "alias@example.com", "of another mailbox")
	notify(srv, alice, "n1")
	m, err := next(stream)
	if n := m.GetNewMail(); err != nil || n.GetId() != "n1" || n.GetFolder() != common.Inbox || n.GetSubject() != "New" {
		t.Errorf("%v, %v", m, err)
	}
	srv.notifier.NotifyMaiboxUpdate(alice, []*common.FolderStat{nil, {Folder: common.Inbox, Total: 3, Unread: 2}})
	m, err = next(stream)
	if want := (&apiv1.FolderStats{Folders: []*apiv1.FolderStat{{Folder: common.Inbox, Total: 3, Unread: 2}}}); err != nil || !proto.Equal(m.GetStats(), want) {
		t.Errorf("%v, %v", m, err)
	}
}

func TestSubscribeForeignMailbox(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, mailbox := range []string{"bob@example.com", ""} {
		stream, err := client.Subscribe(t.Context(), &apiv1.SubscribeRequest{Mailbox: mailbox})
		if err == nil {
			_, err = stream.Recv()
		}
		wantCode(t, err, codes.NotFound, none)
		if count := openPages(srv, mailbox); count != 0 {
			t.Errorf("%d subscribers of %q", count, mailbox)
		}
	}
}

func TestSubscribeSeveralPages(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	conn := aliceClient(t, srv)
	ctx, cancel := context.WithCancel(t.Context())
	first, err := apiv1.NewMailServiceClient(conn).Subscribe(ctx, &apiv1.SubscribeRequest{Mailbox: alice})
	if err != nil {
		t.Fatal(err)
	}
	second := subscribe(t, conn, alice)
	eventually(t, "both pages are there", func() bool { return openPages(srv, alice) == 2 })
	notify(srv, alice, "n1")
	wantMail(t, first, "n1")
	wantMail(t, second, "n1")
	cancel()
	eventually(t, "the first page has left", func() bool { return openPages(srv, alice) == 1 })
	notify(srv, alice, "n2")
	wantMail(t, second, "n2")
}

func TestSubscribeEndsWithSession(t *testing.T) {
	for name, end := range map[string]func(*Server, *fakeWebAuth, []*http.Cookie){
		"logout": func(srv *Server, _ *fakeWebAuth, cookies []*http.Cookie) {
			request(srv, http.MethodGet, "/logout", nil, cookies)
		},
		"new password": func(srv *Server, _ *fakeWebAuth, _ []*http.Cookie) { srv.notifier.closeOthers(alice, "another token") },
		"expired": func(_ *Server, au *fakeWebAuth, _ []*http.Cookie) {
			au.mu.Lock()
			defer au.mu.Unlock()
			delete(au.tokens, alice)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, au, _, _ := newTestServer(t, false)
			if name == "expired" {
				srv.notifier.ping = 20 * time.Millisecond
			}
			cookies := loginCookies(t, srv, alice, fakePassword)
			stream := subscribe(t, apiClient(t, srv, cookies), alice)
			end(srv, au, cookies)
			_, err := next(stream)
			wantCode(t, err, codes.Unauthenticated, none)
			noSubscribers(t, srv)
			srv.keys.mu.Lock()
			defer srv.keys.mu.Unlock()
			if name != "new password" && srv.keys.users[alice] != nil { // that one is about the pages only
				t.Error("the keys of the session are kept")
			}
		})
	}
}

func TestSubscribeStaysWithoutDatabase(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	srv.notifier.ping = 20 * time.Millisecond
	stream := subscribe(t, aliceClient(t, srv), alice)
	au.mu.Lock()
	au.checkErr = errors.New("no database")
	before := au.checks
	au.mu.Unlock()
	eventually(t, "the session was checked", func() bool {
		au.mu.Lock()
		defer au.mu.Unlock()
		return au.checks >= before+3
	})
	notify(srv, alice, "n1")
	wantMail(t, stream, "n1")
}

// The stream would keep every open page signed in for ever.
func TestSubscribeDoesNotExtendSession(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	srv.notifier.ping = 20 * time.Millisecond
	conn := aliceClient(t, srv)
	au.mu.Lock()
	checks, verifies := au.checks, au.verifies
	au.mu.Unlock()
	stream := subscribe(t, conn, alice)
	for range 2 { // nginx cuts a silent connection
		if m, err := stream.Recv(); err != nil || m.GetKeepAlive() == nil {
			t.Fatalf("%v, %v", m, err)
		}
	}
	eventually(t, "the session was checked", func() bool {
		au.mu.Lock()
		defer au.mu.Unlock()
		return au.checks >= checks+5
	})
	au.mu.Lock()
	defer au.mu.Unlock()
	if au.verifies != verifies {
		t.Errorf("extended %d times", au.verifies-verifies)
	}
}

func TestSubscribeOutlivesReadTimeout(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2 %v", http2), func(t *testing.T) {
			srv, _, _, _, _ := newTestServer(t, false)
			cookies := loginCookies(t, srv, alice, fakePassword)
			ts := httptest.NewUnstartedServer(srv)
			ts.EnableHTTP2, ts.Config.ReadTimeout = http2, 200*time.Millisecond
			ts.StartTLS()
			defer ts.Close()
			defer srv.notifier.closeAll()
			r, err := http.NewRequest(http.MethodPost, ts.URL+apiv1.MailService_Subscribe_FullMethodName, strings.NewReader(string(webFrame(t, &apiv1.SubscribeRequest{Mailbox: alice}))))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Content-Type", "application/grpc-web+proto")
			r.Header.Set("Cookie", cookieHeader(cookies))
			res, err := ts.Client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			read := func() *apiv1.SubscribeResponse {
				head := make([]byte, 5)
				if _, err := io.ReadFull(res.Body, head); err != nil || head[0] != 0 {
					t.Fatalf("%v, %v", head, err)
				}
				data := make([]byte, binary.BigEndian.Uint32(head[1:]))
				if _, err := io.ReadFull(res.Body, data); err != nil {
					t.Fatal(err)
				}
				m := new(apiv1.SubscribeResponse)
				if err := proto.Unmarshal(data, m); err != nil {
					t.Fatal(err)
				}
				return m
			}
			if m := read(); m.GetKeepAlive() == nil || (res.ProtoMajor == 2) != http2 {
				t.Fatalf("%s: %v", res.Proto, m)
			}
			time.Sleep(600 * time.Millisecond)
			notify(srv, alice, "n1")
			if m := read(); m.GetNewMail().GetId() != "n1" {
				t.Errorf("%v", m)
			}
		})
	}
}

func TestSubscribeServerStops(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.httpServer.Serve(listener) }()
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stream, err := apiv1.NewMailServiceClient(conn).Subscribe(metadata.AppendToOutgoingContext(t.Context(), "cookie", cookieHeader(cookies)), &apiv1.SubscribeRequest{Mailbox: alice})
	if err == nil {
		_, err = stream.Recv()
	}
	if err != nil {
		srv.Stop()
		t.Fatal(err)
	}
	start := time.Now()
	srv.Stop()
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("stopping took %v", took)
	}
	_, err = next(stream)
	wantCode(t, err, codes.Unavailable, none)
}

func TestSubscribeAfterStop(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	srv.notifier.closeAll()
	stream, err := client.Subscribe(t.Context(), &apiv1.SubscribeRequest{Mailbox: alice})
	if err == nil {
		_, err = stream.Recv()
	}
	wantCode(t, err, codes.Unavailable, none)
}

// A page that doesn't read must not keep its goroutine and memory.
func TestSubscribeWithoutReader(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	srv.notifier.ping, srv.notifier.writeTimeout = 20*time.Millisecond, 100*time.Millisecond
	cookies := loginCookies(t, srv, alice, fakePassword)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer srv.notifier.closeAll()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := webFrame(t, &apiv1.SubscribeRequest{Mailbox: alice})
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/grpc-web+proto\r\nCookie: %s\r\nContent-Length: %d\r\n\r\n%s",
		apiv1.MailService_Subscribe_FullMethodName, cookieHeader(cookies), len(body), body)
	eventually(t, "the page is there", func() bool { return openPages(srv, alice) == 1 })
	big := common.MailMetadata{Id: "n1", Mail: &common.Mail{Header: &common.MailHeader{Subject: strings.Repeat("a", 1<<20)}}}
	eventually(t, "the page is dropped", func() bool {
		srv.notifier.NotifyNewMail(alice, big)
		return openPages(srv, alice) == 0
	})
}
