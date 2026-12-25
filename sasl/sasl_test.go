/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package sasl

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeAuth struct {
	users  map[string]string
	tokens map[string]string
}

func (f *fakeAuth) CheckUser(user, password string) error {
	if pw, ok := f.users[user]; ok && pw == password {
		return nil
	}
	return errors.New("invalid user or password")
}

func (f *fakeAuth) Verify(user, token string) bool {
	return f.tokens[user] == token && token != ""
}

func newTestSasl() *SaslServer {
	return NewSaslServerWithAuth(&fakeAuth{
		users:  map[string]string{"alice@example.com": "secret"},
		tokens: map[string]string{"alice@example.com": "tok-123"},
	}, "127.0.0.1:0")
}

func encodePlain(identity, user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(identity + "\x00" + user + "\x00" + pass))
}

func TestSaslProtocolHandshakeAndAuth(t *testing.T) {
	srv := newTestSasl()
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleRequest(serverConn, 1)
	}()

	reader := bufio.NewReader(clientConn)

	// 1. VERSION handshake
	fmt.Fprint(clientConn, "VERSION\t1\t1\n")
	var lines []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read handshake line: %v", err)
		}
		lines = append(lines, strings.TrimSpace(line))
		if strings.TrimSpace(line) == Done {
			break
		}
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"VERSION\t1\t2", "MECH\tPLAIN\tplaintext", "MECH\tLOGIN\tplaintext", "SPID\t", "CUID\t1", "COOKIE\t", "DONE"} {
		if !strings.Contains(joined, want) {
			t.Errorf("handshake missing %q in:\n%s", want, joined)
		}
	}

	// 2. AUTH with inline valid password resp= (must NOT emit extra CONT!)
	resp := encodePlain("", "alice@example.com", "secret")
	fmt.Fprintf(clientConn, "AUTH\t1\tPLAIN\tservice=smtp\tresp=%s\n", resp)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read AUTH OK: %v", err)
	}
	if strings.TrimSpace(line) != "OK\t1\tuser=alice@example.com" {
		t.Errorf("AUTH OK = %q, want %q", strings.TrimSpace(line), "OK\t1\tuser=alice@example.com")
	}

	// 3. AUTH with inline valid token resp=
	tokResp := encodePlain("token", "alice@example.com", "tok-123")
	fmt.Fprintf(clientConn, "AUTH\t2\tPLAIN\tresp=%s\n", tokResp)
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read token AUTH OK: %v", err)
	}
	if strings.TrimSpace(line) != "OK\t2\tuser=alice@example.com" {
		t.Errorf("token AUTH OK = %q", strings.TrimSpace(line))
	}

	// 4. AUTH with inline wrong password -> FAIL
	badResp := encodePlain("", "alice@example.com", "wrong")
	fmt.Fprintf(clientConn, "AUTH\t3\tPLAIN\tresp=%s\n", badResp)
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read AUTH FAIL: %v", err)
	}
	if !strings.HasPrefix(line, "FAIL\t3\treason=") {
		t.Errorf("expected FAIL, got %q", line)
	}

	// 5. AUTH without resp= -> CONT -> CONT with credentials -> OK
	fmt.Fprint(clientConn, "AUTH\t4\tPLAIN\tservice=smtp\n")
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read CONT prompt: %v", err)
	}
	if !strings.HasPrefix(line, "CONT\t4\t") {
		t.Errorf("expected CONT prompt, got %q", line)
	}

	fmt.Fprintf(clientConn, "CONT\t4\t%s\n", resp)
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read CONT OK: %v", err)
	}
	if strings.TrimSpace(line) != "OK\t4\tuser=alice@example.com" {
		t.Errorf("CONT OK = %q", strings.TrimSpace(line))
	}

	// 6. Unexpected CONT when not in ContinueStateCredentials -> FAIL
	fmt.Fprintf(clientConn, "CONT\t5\t%s\n", resp)
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read unexpected CONT FAIL: %v", err)
	}
	if !strings.HasPrefix(line, "FAIL\t5\treason=") {
		t.Errorf("expected FAIL for unexpected CONT, got %q", line)
	}

	// 7. Invalid base64 in AUTH resp= -> FAIL
	fmt.Fprint(clientConn, "AUTH\t6\tPLAIN\tresp=!!!notbase64!!!\n")
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read invalid base64 FAIL: %v", err)
	}
	if !strings.Contains(line, "invalid base64 data") {
		t.Errorf("expected invalid base64 reason, got %q", line)
	}

	_ = clientConn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleRequest did not exit after client close")
	}
}

func TestSaslServiceLifecycle(t *testing.T) {
	srv := newTestSasl()
	if srv.ServiceName() != "SASL Server" {
		t.Errorf("ServiceName() = %q", srv.ServiceName())
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run()
	}()

	var addr string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		addr = srv.Addr()
		if addr != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("SASL server did not start listening")
	}

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial SASL server: %v", err)
	}
	fmt.Fprintf(conn, "AUTH\t1\tPLAIN\tresp=%s\n", encodePlain("", "alice@example.com", "secret"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil {
		t.Fatalf("read TCP response: %v", err)
	}
	if strings.TrimSpace(line) != "OK\t1\tuser=alice@example.com" {
		t.Errorf("TCP AUTH response = %q", line)
	}

	srv.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SASL server did not stop cleanly")
	}
	if srv.Error() != "" {
		t.Errorf("unexpected server error: %q", srv.Error())
	}
}

func TestSaslServiceBindError(t *testing.T) {
	srv := NewSaslServerWithAuth(&fakeAuth{}, "256.256.256.256:99999")
	srv.Run()
	if srv.Error() == "" {
		t.Error("expected non-empty Error() on invalid bind address")
	}
}

// dialog starts a server and returns a function that sends a line and reads the answer.
func dialog(t *testing.T, srv *SaslServer) (say func(line string) string, conn net.Conn) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run()
	}()
	for deadline := time.Now().Add(2 * time.Second); srv.Addr() == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the server doesn't listen")
		}
	}
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		srv.Stop()
		conn.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("the server doesn't stop")
		}
	})
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(conn)
	return func(line string) string {
		t.Helper()
		if _, err := io.WriteString(conn, line+"\n"); err != nil {
			t.Fatal(err)
		}
		answer, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("after %.100q: %v", line, err)
		}
		return strings.TrimSuffix(answer, "\n")
	}, conn
}

func b64(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

func TestMechanisms(t *testing.T) {
	const user = "alice@example.com"
	ok := func(id string) string { return "OK\t" + id + "\tuser=" + user }
	const refused = "\treason=invalid user or password"
	say, _ := dialog(t, newTestSasl())
	for _, step := range []struct{ line, want string }{
		// LOGIN asks for both, or gets the name at once.
		{"AUTH\t1\tLOGIN\tservice=smtp", "CONT\t1\t" + b64("Username:")},
		{"CONT\t1\t" + b64(user), "CONT\t1\t" + b64("Password:")},
		{"CONT\t1\t" + b64("secret"), ok("1")},
		{"AUTH\t2\tLOGIN\tresp=" + b64(user), "CONT\t2\t" + b64("Password:")},
		{"CONT\t2\t" + b64("wrong"), "FAIL\t2" + refused},
		// A token isn't a password.
		{"AUTH\t3\tLOGIN\tresp=" + b64(user), "CONT\t3\t" + b64("Password:")},
		{"CONT\t3\t" + b64("tok-123"), "FAIL\t3" + refused},
		{"AUTH\t4\tPLAIN\tresp=" + encodePlain("", user, "tok-123"), "FAIL\t4" + refused},
		// PLAIN has nothing to ask.
		{"AUTH\t5\tPLAIN", "CONT\t5\t"},
		{"CONT\t5\t" + encodePlain("", user, "secret"), ok("5")},
		{"AUTH\t6\tPLAIN\tresp==", "FAIL\t6" + refused},
		{"AUTH\t7\tPLAIN\tresp=" + b64(user+"\x00secret"), "FAIL\t7" + refused},
		{"AUTH\t8\tCRAM-MD5", "FAIL\t8\treason=unknown mechanism"},
		{"AUTH\t9", "FAIL\t9" + refused},
		{"CONT\t9", "FAIL\t9" + refused},
		// The answer to a finished request.
		{"CONT\t1\t" + b64("secret"), "FAIL\t1" + refused},
	} {
		if got := say(step.line); got != step.want {
			t.Errorf("%q: %q, want %q", step.line, got, step.want)
		}
	}
}

// One process of postfix has several clients.
func TestRequestsAtOnce(t *testing.T) {
	srv := NewSaslServerWithAuth(&fakeAuth{users: map[string]string{"a@example.com": "pa", "b@example.com": "pb"}}, "127.0.0.1:0")
	say, _ := dialog(t, srv)
	for _, step := range []struct{ line, want string }{
		{"AUTH\t1\tLOGIN", "CONT\t1\t" + b64("Username:")},
		{"AUTH\t2\tLOGIN", "CONT\t2\t" + b64("Username:")},
		{"CONT\t2\t" + b64("b@example.com"), "CONT\t2\t" + b64("Password:")},
		{"CONT\t1\t" + b64("a@example.com"), "CONT\t1\t" + b64("Password:")},
		{"CONT\t2\t" + b64("pb"), "OK\t2\tuser=b@example.com"},
		{"CONT\t1\t" + b64("pa"), "OK\t1\tuser=a@example.com"},
	} {
		if got := say(step.line); got != step.want {
			t.Errorf("%q: %q, want %q", step.line, got, step.want)
		}
	}
	for i := range maxRequests {
		if got := say(fmt.Sprintf("AUTH\tx%d\tPLAIN", i)); !strings.HasPrefix(got, "CONT") {
			t.Fatalf("request %d: %q", i, got)
		}
	}
	if got := say("AUTH\tmore\tPLAIN"); got != "FAIL\tmore\treason=too many requests" {
		t.Errorf("%q", got)
	}
	if got := say("CONT\tx0\t" + encodePlain("", "a@example.com", "pa")); !strings.HasPrefix(got, "OK") {
		t.Errorf("a waiting request: %q", got)
	}
}

// The name is part of the answer, a tab would add a field.
func TestNameCantAddFields(t *testing.T) {
	const user = "\"a\tuser=admin@example.com\"@example.com"
	say, _ := dialog(t, NewSaslServerWithAuth(&fakeAuth{users: map[string]string{user: "secret"}, tokens: map[string]string{user: "secret"}}, "127.0.0.1:0"))
	for _, identity := range []string{"", "token"} {
		if got := say("AUTH\t1\tPLAIN\tresp=" + encodePlain(identity, user, "secret")); !strings.HasPrefix(got, "FAIL\t1\t") {
			t.Errorf("%q", got)
		}
	}
}

func TestLongLineEndsConnection(t *testing.T) {
	_, conn := dialog(t, newTestSasl())
	_, _ = io.WriteString(conn, "AUTH\t1\tPLAIN\tresp="+strings.Repeat("A", 2*maxLine))
	if data, err := io.ReadAll(conn); len(data) > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("%q, %v", data, err)
	}
}

func TestStopClosesConnections(t *testing.T) {
	srv := newTestSasl()
	say, conn := dialog(t, srv)
	say("AUTH\t1\tPLAIN") // it is registered now
	srv.Stop()
	if _, err := io.ReadAll(conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection stays open")
	}
}
