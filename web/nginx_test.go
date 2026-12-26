package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/wizard"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// oldNginx is what the README had before the API, many servers still use it.
const oldNginx = `
    listen 443 ssl;
    server_name mail.example.com;

    location / {
        proxy_pass http://localhost:65200;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/privkey.pem;
`

// nginxOfReadme returns the present example.
func nginxOfReadme(t *testing.T) string {
	text, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ = bytes.Cut(text, []byte("\n# Nginx\n"))
	_, text, _ = bytes.Cut(text, []byte("```\n"))
	example, _, ok := bytes.Cut(text, []byte("```\n"))
	if !ok {
		t.Fatal("the README has no example")
	}
	return string(example)
}

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// It needs Docker and the images, it doesn't download them.
func TestThroughNginx(t *testing.T) {
	if testing.Short() {
		t.Skip("starts containers")
	}
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("no Docker")
	}
	for _, image := range []string{"nginx:1.18-alpine", "nginx:stable-alpine"} {
		if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
			t.Logf("%s isn't there, get it with docker pull", image)
			continue
		}
		for _, example := range []struct {
			name     string
			tls      bool // gostfix has a certificate
			grpc     bool
			mailSize int
		}{{"wizard", true, true, 30 << 20}, {"README", false, true, 30 << 20}, {"old README", false, false, 500 << 10}} {
			t.Run(image+" "+example.name, func(t *testing.T) {
				t.Parallel()
				testNginx(t, image, example.name, example.tls, example.grpc, example.mailSize)
			})
		}
	}
}

func testNginx(t *testing.T, image, name string, useTLS, grpcToo bool, mailSize int) {
	srv, _, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	cookies := loginCookies(t, srv, alice, fakePassword)
	dir := t.TempDir()
	writeTestCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"), 1, time.Now())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if useTLS {
			srv.httpServer.Protocols = nil
			_ = srv.httpServer.ServeTLS(listener, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
		} else {
			_ = srv.httpServer.Serve(listener)
		}
	}()
	defer srv.Stop()

	backend, address := listener.Addr().String(), freePort(t)
	var block string
	switch name {
	case "wizard":
		block = wizard.NginxExample(wizard.Options{Hostname: "mail.example.com", DataDir: "/data", WebAddress: "127.0.0.1", WebPort: 65200})
		block = strings.ReplaceAll(block, "127.0.0.1:65200", backend)
	case "README":
		block = "server {" + nginxOfReadme(t) + "}"
	default:
		block = "server {" + oldNginx + "}"
	}
	var lines []string
	for _, line := range strings.Split(block, "\n") {
		switch words := strings.Fields(line); {
		case len(words) > 0 && words[0] == "ssl_certificate":
			line = "ssl_certificate /etc/nginx/test/cert.pem;"
		case len(words) > 0 && words[0] == "ssl_certificate_key":
			line = "ssl_certificate_key /etc/nginx/test/key.pem;"
		}
		line = strings.Replace(line, "listen 443", "listen "+address, 1)
		lines = append(lines, strings.ReplaceAll(line, "localhost:65200", backend))
	}
	if err := os.WriteFile(filepath.Join(dir, "default.conf"), []byte(strings.Join(lines, "\n")), 0644); err != nil {
		t.Fatal(err)
	}

	container := fmt.Sprintf("gostfix-nginxtest-%d-%s", os.Getpid(), address[strings.LastIndex(address, ":")+1:])
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })
	if out, err := exec.Command("docker", "run", "-d", "--rm", "--pull", "never", "--name", container, "--network", "host",
		"-v", dir+":/etc/nginx/test:ro", "-v", filepath.Join(dir, "default.conf")+":/etc/nginx/conf.d/default.conf:ro", image).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	eventually(t, "nginx listens", func() bool {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err != nil {
			return false
		}
		return conn.Close() == nil
	})

	insecure := &tls.Config{InsecureSkipVerify: true}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: insecure, ForceAttemptHTTP2: true}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	call := func(method string, request proto.Message) *http.Response {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+address+method, bytes.NewReader(webFrame(t, request)))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/grpc-web+proto")
		r.Header.Set("Cookie", cookieHeader(cookies))
		r.Header.Set("Sec-Fetch-Site", "same-origin") // $host has no port, so Origin differs here
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", method, res.Status)
		}
		return res
	}

	res := call(apiv1.MailService_GetAccount_FullMethodName, &apiv1.GetAccountRequest{})
	_, data := readFrame(t, res.Body)
	account := new(apiv1.GetAccountResponse)
	if err := proto.Unmarshal(data, account); err != nil || account.FullName != "Alice Smith" {
		t.Errorf("%v, %v", account, err)
	}
	if text := trailersOf(t, res); !hasLine(text, "grpc-status: 0") {
		t.Errorf("trailers %q", text)
	}
	if text := trailersOf(t, call(apiv1.MailService_GetMail_FullMethodName, &apiv1.GetMailRequest{Id: "unknown"})); !hasLine(text, "grpc-status: 5") {
		t.Errorf("trailers %q", text)
	}
	mail := &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net"}, Text: strings.Repeat("a", mailSize)}
	_, _ = io.Copy(io.Discard, call(apiv1.MailService_SendMail_FullMethodName, mail).Body)
	if len(*sent) != 1 {
		t.Errorf("%d mails were sent", len(*sent))
	}

	stream := call(apiv1.MailService_Subscribe_FullMethodName, &apiv1.SubscribeRequest{Mailbox: alice})
	readFrame(t, stream.Body) // it is connected
	start := time.Now()
	notify(srv, alice, "n1")
	_, data = readFrame(t, stream.Body)
	event := new(apiv1.SubscribeResponse)
	if err := proto.Unmarshal(data, event); err != nil || event.GetNewMail().GetId() != "n1" || time.Since(start) > 2*time.Second {
		t.Errorf("%v, %v after %v", event, err, time.Since(start))
	}

	if !grpcToo {
		return
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(insecure)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	program := apiv1.NewMailServiceClient(conn)
	ctx = metadata.AppendToOutgoingContext(ctx, "cookie", cookieHeader(cookies))
	if account, err := program.GetAccount(ctx, &apiv1.GetAccountRequest{}); err != nil || account.FullName != "Alice Smith" {
		t.Errorf("gRPC: %v, %v", account, err)
	}
	_, err = program.GetMail(ctx, &apiv1.GetMailRequest{Id: "unknown"})
	wantCode(t, err, codes.NotFound, none)
	events, err := program.Subscribe(ctx, &apiv1.SubscribeRequest{Mailbox: alice})
	if err == nil {
		_, err = events.Recv()
	}
	if err != nil {
		t.Fatal(err)
	}
	notify(srv, alice, "n2")
	wantMail(t, events, "n2")
}
