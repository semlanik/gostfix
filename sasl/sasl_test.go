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
	"net"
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
		srv.handleRequest(serverConn)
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
	for _, want := range []string{"VERSION\t1\t2", "MECH\tPLAIN\tplaintext", "MECH\tLOGIN\tplaintext", "SPID\t", "CUID\t", "COOKIE\t", "DONE"} {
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
