package web

import (
	"bufio"
	"crypto/tls"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func readMessage(t *testing.T, raw string) (*mail.Message, string) {
	t.Helper()
	if strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\n") || strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\r") {
		t.Errorf("not all lines end with CRLF: %q", raw)
	}
	for _, line := range strings.Split(raw, "\r\n") {
		if len(line) > 998 {
			t.Errorf("a line has %d bytes", len(line))
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil {
		t.Fatal(err)
	}
	return m, string(body)
}

func TestOutgoingMail(t *testing.T) {
	templater, err := NewTemplater("templates", ".")
	if err != nil {
		t.Fatal(err)
	}
	many := make([]string, 100)
	for i := range many {
		many[i] = strings.Repeat("a", 30) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "@example.net"
	}
	for name, tt := range map[string]struct {
		m       outgoingMail
		subject string
	}{
		"simple":          {outgoingMail{To: []string{"bob@example.net"}, Subject: "A & B <c>", Text: "A & B <c>\r\n.\r\n\"d\" = é\r\n"}, "A & B <c>"},
		"more headers":    {outgoingMail{To: []string{"bob@example.net"}, Subject: "x\r\nBcc: eve@example.net\r\n\r\nbody", Text: "t"}, "x  Bcc: eve@example.net    body"},
		"other languages": {outgoingMail{To: []string{"bob@example.net"}, Subject: strings.Repeat("Привет ", 40), Text: "Привет\r\n"}, strings.Repeat("Привет ", 40)},
		"long":            {outgoingMail{To: many, Cc: many, Subject: strings.Repeat("word ", 400), Text: strings.Repeat("x", 5000)}, strings.Repeat("word ", 400)},
	} {
		t.Run(name, func(t *testing.T) {
			tt.m.From, tt.m.Bcc, tt.m.Date = alice, []string{"secret@example.net"}, time.Unix(1700000000, 0)
			raw, err := templater.ExecuteMail(tt.m)
			if err != nil {
				t.Fatal(err)
			}
			m, body := readMessage(t, raw)
			if body != tt.m.Text {
				t.Errorf("body = %q", body)
			}
			subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			if err != nil || strings.TrimSpace(subject) != strings.TrimSpace(tt.subject) {
				t.Errorf("subject = %q, %v", subject, err)
			}
			if strings.Contains(raw, "secret@") || m.Header.Get("Bcc") != "" || m.Header.Get("From") != alice || m.Header.Get("Mime-Version") != "1.0" {
				t.Errorf("header = %v", m.Header)
			}
			if to, err := m.Header.AddressList("To"); err != nil || len(to) != len(tt.m.To) {
				t.Errorf("To = %v, %v", to, err)
			}
			if _, ok := m.Header["Cc"]; ok != (tt.m.Cc != nil) {
				t.Errorf("Cc = %v", m.Header["Cc"])
			}
		})
	}
	if _, err := templater.ExecuteMail(outgoingMail{From: alice, To: []string{"bob@example.net\r\nX: y"}}); err == nil {
		t.Error("an address with a line break")
	}
}

func TestParseRecipients(t *testing.T) {
	got, err := parseRecipients(" Bob@Example.net ,, carol@example.net")
	if err != nil || !slices.Equal(got, []string{"Bob@Example.net", "carol@example.net"}) {
		t.Errorf("%q, %v", got, err)
	}
	for _, list := range []string{"bob", "bob@example.net, carol", "bob@example.net\r\nX: y", "<bob@example.net>"} {
		if got, err := parseRecipients(list); err == nil {
			t.Errorf("%q: %q", list, got)
		}
	}
}

func TestHandleNewMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	var to []string
	var raw string
	srv.mailSender = func(_, user, token, from string, recipients []string, message string) error {
		if user != alice || token != "tok-"+alice || from != alice {
			t.Errorf("sent as %q %q %q", user, token, from)
		}
		to, raw = recipients, message
		return nil
	}
	cookies := loginCookies(t, srv, alice, fakePassword)
	send := func(form url.Values) int {
		return request(srv, http.MethodPost, "/m/0/sendNewMail", form, cookies).Code
	}
	if code := send(url.Values{"to": {"bob@example.net"}, "cc": {"carol@example.net,bob@example.net"}, "bcc": {"dave@example.net"},
		"subject": {"s"}, "body": {"A & B"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if !slices.Equal(to, []string{"bob@example.net", "carol@example.net", "dave@example.net"}) || strings.Contains(raw, "dave") {
		t.Errorf("sent to %q\n%s", to, raw)
	}
	if h := st.savedMails[0]; h.Header.Bcc != "dave@example.net" || h.Body.PlainText != "A &amp; B" {
		t.Errorf("stored: %+v %+v", h.Header, h.Body)
	}
	for _, form := range []url.Values{{}, {"to": {"bob@example.net,wrong"}}, {"to": {"bob@example.net"}, "bcc": {"wrong"}}} {
		if to = nil; send(form) != http.StatusBadRequest || to != nil {
			t.Errorf("%v was sent to %q", form, to)
		}
	}
	if len(st.savedMails) != 1 {
		t.Errorf("%d mails are stored", len(st.savedMails))
	}
}

// fakePostfix refuses refused@example.net. It returns the commands of a connection.
func fakePostfix(t *testing.T) (address string, commands <-chan []string) {
	t.Helper()
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	writeTestCert(t, cert, key, 1, time.Now())
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	result := make(chan []string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var got []string
		defer func() { result <- got }()
		r := bufio.NewReader(conn)
		say := func(text string) { _, _ = io.WriteString(conn, text+"\r\n") }
		say("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			got = append(got, line)
			switch {
			case strings.HasPrefix(line, "EHLO"):
				say("250-test\r\n250-STARTTLS\r\n250 AUTH PLAIN")
			case line == "STARTTLS":
				say("220 go")
				conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{pair}})
				r = bufio.NewReader(conn)
			case strings.HasPrefix(line, "AUTH"):
				say("235 ok")
			case strings.Contains(line, "refused@"):
				say("550 no such user")
			case line == "DATA":
				say("354 go")
				for line != ".\r\n" {
					if line, err = r.ReadString('\n'); err != nil {
						return
					}
				}
				say("250 stored")
			case line == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return l.Addr().String(), result
}

func TestDefaultSendMail(t *testing.T) {
	defer func(addresses []string) { smtpAddresses = addresses }(smtpAddresses)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()

	address, commands := fakePostfix(t)
	smtpAddresses = []string{closed.Addr().String(), address} // the first port isn't open
	if err := defaultSendMail("example.com", alice, "token", alice, []string{"bob@example.net"}, "Subject: s\r\n\r\ntext\r\n"); err != nil {
		t.Fatal(err)
	}
	if got := <-commands; !slices.Contains(got, "DATA") || !slices.Contains(got, "STARTTLS") {
		t.Errorf("%q", got)
	}

	address, commands = fakePostfix(t)
	smtpAddresses = []string{address}
	err = defaultSendMail("example.com", alice, "token", alice, []string{"bob@example.net", "refused@example.net"}, "x")
	if err == nil || !strings.Contains(err.Error(), "refused@example.net") {
		t.Errorf("err = %v", err)
	}
	if got := <-commands; slices.Contains(got, "DATA") {
		t.Errorf("sent although a recipient was refused: %q", got)
	}

	smtpAddresses = []string{closed.Addr().String()}
	if err := defaultSendMail("example.com", alice, "token", alice, nil, ""); err == nil {
		t.Error("nobody listens")
	}
}
