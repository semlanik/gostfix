package lmtp

import (
	"bytes"
	"context"
	"errors"
	"log"
	"math"
	"net"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/delivery"
	"gostfix/mailcrypt"

	"github.com/emersion/go-smtp"
)

var _ delivery.Receiver = (*Server)(nil)

type stored struct {
	email, id string
	mail      *common.Mail
}

// fakeStorage refuses an ID that it has, like the database.
type fakeStorage struct {
	mu      sync.Mutex
	emails  []string
	stored  []stored
	hasErr  error
	saveErr map[string]error                // by address
	block   func(ctx context.Context) error // runs before a mail is stored
}

func (f *fakeStorage) HasEmail(_ context.Context, email string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.emails {
		if e == email {
			return true, f.hasErr
		}
	}
	return false, f.hasErr
}

func (f *fakeStorage) HasMail(_ context.Context, _, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.stored {
		if s.id == id {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStorage) DeliveryKey(context.Context, string) (*mailcrypt.MailboxKey, error) {
	return nil, nil
}

func (f *fakeStorage) DeliverMail(ctx context.Context, email, id string, m *common.Mail, _ *mailcrypt.MailboxKey) error {
	if f.block != nil {
		if err := f.block(ctx); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.saveErr[email]; err != nil {
		return err
	}
	for _, s := range f.stored {
		if s.id == id {
			return common.ErrMailExists
		}
	}
	f.stored = append(f.stored, stored{email, id, m})
	return nil
}

func (f *fakeStorage) mails() []stored {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stored(nil), f.stored...)
}

type fixture struct {
	*testing.T
	storage     *fakeStorage
	server      *Server
	attachments string
	done        chan struct{}
}

func newInbox(t *testing.T, storage delivery.Storage, attachments string) *delivery.Inbox {
	t.Helper()
	inbox, err := delivery.NewInbox(storage, attachments, "")
	if err != nil {
		t.Fatal(err)
	}
	return inbox
}

func start(t *testing.T) *fixture { return startWithLimit(t, 0) }

func startWithLimit(t *testing.T, maxMessage int64) *fixture {
	t.Helper()
	f := &fixture{T: t, attachments: t.TempDir(), done: make(chan struct{}),
		storage: &fakeStorage{emails: []string{"alice@example.com", "bob@example.com"}, saveErr: map[string]error{}}}
	f.server = NewServer(newInbox(t, f.storage, f.attachments), "127.0.0.1:0", "mail.example.com", maxMessage)
	go func() {
		defer close(f.done)
		f.server.Run()
	}()
	t.Cleanup(f.stop)
	for deadline := time.Now().Add(3 * time.Second); f.server.Addr() == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the server doesn't listen: %q", f.server.Error())
		}
	}
	return f
}

func (f *fixture) stop() {
	f.server.Stop()
	select {
	case <-f.done:
	case <-time.After(10 * time.Second):
		f.Error("Run doesn't end after Stop")
	}
}

func (f *fixture) dial() *smtp.Client {
	f.Helper()
	conn, err := net.Dial("tcp", f.server.Addr())
	if err != nil {
		f.Fatal(err)
	}
	c := smtp.NewClientLMTP(conn)
	f.Cleanup(func() { _ = c.Close() })
	return c
}

// send returns the refusal for each recipient, nil is success.
func (f *fixture) send(c *smtp.Client, message string, to ...string) map[string]*smtp.SMTPError {
	f.Helper()
	if err := c.Mail("sender@example.org", nil); err != nil {
		f.Fatal(err)
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt, nil); err != nil {
			f.Fatalf("%s: %v", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		f.Fatal(err)
	}
	if _, err := w.Write([]byte(message)); err != nil {
		f.Fatal(err)
	}
	answers := map[string]*smtp.SMTPError{}
	if _, err := w.CloseWithLMTPResponse(); err != nil {
		var refused smtp.LMTPDataError
		if !errors.As(err, &refused) {
			f.Fatal(err)
		}
		for rcpt, err := range refused {
			answers[rcpt] = err
		}
	}
	return answers
}

// temporary checks that postfix keeps the mail and doesn't learn the reason.
func temporary(t *testing.T, err error) {
	t.Helper()
	var answer *smtp.SMTPError
	if !errors.As(err, &answer) || answer == nil || answer.Code != 451 || answer.EnhancedCode != (smtp.EnhancedCode{4, 3, 0}) || !strings.HasSuffix(answer.Message, "The mail can't be stored now") {
		t.Errorf("answer = %+v, want 451 4.3.0 without a reason", answer)
	}
}

func (f *fixture) files() int {
	f.Helper()
	entries, err := os.ReadDir(f.attachments)
	if err != nil {
		f.Fatal(err)
	}
	return len(entries)
}

const plain = "From: Bob <bob@example.org>\r\nTo: alice@example.com\r\nDate: Mon, 01 Jan 2024 10:00:00 +0000\r\nSubject: Hi\r\n\r\nHello\r\nFrom here on\r\n"

const withAttachment = "From: bob@example.org\r\nTo: alice@example.com\r\nDate: Mon, 01 Jan 2024 10:00:00 +0000\r\nSubject: File\r\n" +
	"Content-Type: multipart/mixed; boundary=\"b\"\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nSee file\r\n" +
	"--b\r\nContent-Type: text/plain; name=\"a.txt\"\r\nContent-Disposition: attachment; filename=\"a.txt\"\r\n\r\nattached\r\n--b--\r\n"

func TestDeliver(t *testing.T) {
	f := start(t)
	c := f.dial()
	// Postfix passes the address as the sender wrote it.
	if got := f.send(c, plain, "Alice@Example.com"); got["Alice@Example.com"] != nil {
		t.Fatalf("answers: %v", got)
	}
	mails := f.storage.mails()
	if len(mails) != 1 || mails[0].email != "alice@example.com" {
		t.Fatalf("stored: %+v", mails)
	}
	m := mails[0].mail
	if m.Header.Subject != "Hi" || !strings.Contains(m.Body.PlainText, "From here on") {
		t.Errorf("mail: %v", m)
	}
	if len(mails[0].id) != 24 {
		t.Errorf("id = %q", mails[0].id)
	}
}

// Postfix keeps the connection for the next message.
func TestDeliverSeveralMessages(t *testing.T) {
	f := start(t)
	c := f.dial()
	f.send(c, plain, "alice@example.com")
	if err := c.Mail("other@example.org", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("alice@example.com", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	f.send(c, "Subject: No sender\r\n\r\nx\r\n", "bob@example.com")
	mails := f.storage.mails()
	if len(mails) != 2 || mails[1].email != "bob@example.com" || mails[1].mail.Header.From != "sender@example.org" {
		t.Errorf("stored: %+v", mails)
	}
}

func TestDeliverSeveralRecipients(t *testing.T) {
	f := start(t)
	f.storage.saveErr["bob@example.com"] = errors.New("SECRET failure")
	got := f.send(f.dial(), withAttachment, "alice@example.com", "BOB@example.com")
	if got["alice@example.com"] != nil {
		t.Errorf("alice: %v", got["alice@example.com"])
	}
	temporary(t, got["BOB@example.com"])
	if n := f.files(); n != 1 {
		t.Errorf("%d attachments, want only the one of alice", n)
	}

	// Every mail owns its attachments: deleting one must not break the other.
	delete(f.storage.saveErr, "bob@example.com")
	f.send(f.dial(), withAttachment, "bob@example.com")
	mails := f.storage.mails()
	if len(mails) != 2 || mails[0].mail.Body.Attachments[0].Id == mails[1].mail.Body.Attachments[0].Id || f.files() != 2 {
		t.Errorf("stored: %+v, %d files", mails, f.files())
	}
}

func TestSameMailTwice(t *testing.T) {
	f := start(t)
	for range 2 {
		if got := f.send(f.dial(), withAttachment, "alice@example.com"); got["alice@example.com"] != nil {
			t.Fatalf("answers: %v", got)
		}
	}
	if n := len(f.storage.mails()); n != 1 {
		t.Errorf("%d mails, want 1", n)
	}
	if n := f.files(); n != 1 {
		t.Errorf("%d attachments, want 1", n)
	}
}

func TestRecipients(t *testing.T) {
	f := start(t)
	c := f.dial()
	if err := c.Mail("", nil); err != nil { // a bounce
		t.Fatal(err)
	}
	var unknown *smtp.SMTPError
	if err := c.Rcpt("nobody@example.com", nil); !errors.As(err, &unknown) || unknown.Code != 550 || unknown.EnhancedCode != (smtp.EnhancedCode{5, 1, 1}) {
		t.Errorf("unknown address: %v, want 550 5.1.1", err)
	}
	f.storage.mu.Lock()
	f.storage.hasErr = errors.New("SECRET database")
	f.storage.mu.Unlock()
	temporary(t, c.Rcpt("alice@example.com", nil))
}

// The database is asked again by postfix, nothing may stay behind.
func TestTemporaryErrors(t *testing.T) {
	f := start(t)
	f.storage.saveErr["alice@example.com"] = errors.New("down")
	temporary(t, f.send(f.dial(), withAttachment, "alice@example.com")["alice@example.com"])
	if n := f.files(); n != 0 {
		t.Errorf("%d attachments stay", n)
	}

	if err := os.RemoveAll(f.attachments); err != nil {
		t.Fatal(err)
	}
	delete(f.storage.saveErr, "alice@example.com")
	temporary(t, f.send(f.dial(), withAttachment, "alice@example.com")["alice@example.com"])
	if len(f.storage.mails()) != 0 {
		t.Error("stored without its attachment")
	}
}

// halfMessage sends the start of a message.
func (f *fixture) halfMessage() *textproto.Conn {
	f.Helper()
	c, err := textproto.Dial("tcp", f.server.Addr())
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = c.Close() })
	if _, _, err := c.ReadResponse(220); err != nil {
		f.Fatal(err)
	}
	for _, step := range []struct {
		line string
		code int
	}{{"LHLO x", 250}, {"MAIL FROM:<a@example.org>", 250}, {"RCPT TO:<alice@example.com>", 250}, {"DATA", 354}} {
		if err := c.PrintfLine("%s", step.line); err != nil {
			f.Fatal(err)
		}
		if _, _, err := c.ReadResponse(step.code); err != nil {
			f.Fatal(err)
		}
	}
	if err := c.PrintfLine("Subject: half\r\n\r\nhalf"); err != nil {
		f.Fatal(err)
	}
	return c
}

// The client goes away in the middle of the message.
func TestIncompleteMessage(t *testing.T) {
	f := start(t)
	if err := f.halfMessage().Close(); err != nil {
		t.Fatal(err)
	}
	f.stop() // waits for the delivery
	if n := len(f.storage.mails()); n != 0 {
		t.Errorf("%d mails stored", n)
	}
}

// Nothing is stored yet, so there is nothing to wait for.
func TestStopWithStalledMessage(t *testing.T) {
	f := start(t)
	f.halfMessage()
	time.Sleep(50 * time.Millisecond) // the server reads now
	began := time.Now()
	f.stop()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("Stop took %v", took)
	}
	if n := len(f.storage.mails()); n != 0 {
		t.Errorf("%d mails stored", n)
	}
}

func TestMaxMessage(t *testing.T) {
	for limit, want := range map[int64]int64{0: 0, 10240000: 64 << 20, 50 << 20: 100 << 20, math.MaxInt64: math.MaxInt64} {
		if got := MaxMessage(limit); got != want {
			t.Errorf("MaxMessage(%d) = %d, want %d", limit, got, want)
		}
	}
	f := startWithLimit(t, 1000)
	c := f.dial()
	f.send(c, plain, "alice@example.com")
	if answers := f.send(c, strings.Replace(plain, "Hello", strings.Repeat("x", 2000), 1), "alice@example.com"); answers["alice@example.com"] == nil {
		t.Error("a message over the limit is accepted")
	}
	if n := len(f.storage.mails()); n != 1 {
		t.Errorf("%d mails stored", n)
	}
}

// With BDAT the message may be read when the session is over already.
func TestNoDeliveryAfterEndOfSession(t *testing.T) {
	f := start(t)
	for name, end := range map[string]func(*session){
		"logout": func(c *session) { _ = c.Logout() },
		"reset":  (*session).Reset,
	} {
		c := &session{server: f.server}
		if err := errors.Join(c.Mail("a@example.org", nil), c.Rcpt("alice@example.com", nil)); err != nil {
			t.Fatal(err)
		}
		end(c)
		if err := c.LMTPData(strings.NewReader(plain), nil); !errors.Is(err, errStopping) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.server.deliveries != 0 || len(f.storage.mails()) != 0 {
		t.Errorf("%d deliveries run, %d mails", f.server.deliveries, len(f.storage.mails()))
	}
}

type noStatus struct{}

func (noStatus) SetStatus(string, error) {}

// For the race detector, and Stop has to end afterwards.
func TestSessionEndsDuringDelivery(t *testing.T) {
	f := start(t)
	for range 50 {
		c := &session{server: f.server}
		if err := errors.Join(c.Mail("a@example.org", nil), c.Rcpt("alice@example.com", nil)); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { _ = c.LMTPData(strings.NewReader(plain), noStatus{}) })
		wg.Go(c.Reset)
		wg.Go(func() { _ = c.Logout() })
		wg.Wait()
	}
	began := time.Now()
	f.stop()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("Stop took %v, a delivery never ended", took)
	}
}

// Postfix has accepted the message, so gostfix may not refuse its form.
func TestExtensionsAndLongLines(t *testing.T) {
	f := start(t)
	c := f.dial()
	for _, name := range []string{"8BITMIME", "SMTPUTF8"} {
		if ok, _ := c.Extension(name); !ok {
			t.Errorf("%s isn't offered", name)
		}
	}
	long := strings.Repeat("ä", 3<<20)
	f.send(c, strings.Replace(plain, "Hello", long, 1), "alice@example.com")
	if mails := f.storage.mails(); len(mails) != 1 || !strings.Contains(mails[0].mail.Body.PlainText, long) {
		t.Error("the long line isn't complete")
	}
}

// sendDuringStop stops the server while a delivery runs.
func sendDuringStop(t *testing.T, block func(ctx context.Context) error) (answer error, stored int, took time.Duration) {
	t.Helper()
	f := start(t)
	running := make(chan struct{})
	f.storage.block = func(ctx context.Context) error {
		close(running)
		return block(ctx)
	}
	c, client := f.dial(), make(chan error, 1)
	go func() {
		client <- c.SendMail("sender@example.org", []string{"alice@example.com"}, strings.NewReader(plain))
	}()
	<-running
	began := time.Now()
	f.server.Stop()
	<-f.done
	took = time.Since(began)
	return <-client, len(f.storage.mails()), took
}

func TestStopFinishesDelivery(t *testing.T) {
	answer, stored, took := sendDuringStop(t, func(context.Context) error {
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if answer != nil || stored != 1 || took > 2*time.Second {
		t.Errorf("answer %v, %d mails, Stop took %v", answer, stored, took)
	}
}

// Docker kills the container after 10 s.
func TestStopCancelsDelivery(t *testing.T) {
	answer, stored, took := sendDuringStop(t, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if answer == nil || stored != 0 || took < 4*time.Second || took > 8*time.Second {
		t.Errorf("answer %v, %d mails, Stop took %v, want about 5 s", answer, stored, took)
	}
}

// Postfix keeps connections open, that must not delay the end.
func TestStopWithIdleConnection(t *testing.T) {
	f := start(t)
	f.send(f.dial(), plain, "alice@example.com")
	began := time.Now()
	f.stop()
	if took := time.Since(began); took > time.Second {
		t.Errorf("Stop took %v", took)
	}
}

func TestRepeatedRecipient(t *testing.T) {
	f := start(t)
	got := f.send(f.dial(), plain, "alice@example.com", "alice@example.com", "ALICE@example.com")
	if got["alice@example.com"] != nil || got["ALICE@example.com"] != nil || len(f.storage.mails()) != 1 {
		t.Errorf("answers %v, %d mails", got, len(f.storage.mails()))
	}
}

func TestPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := NewServer(newInbox(t, &fakeStorage{}, t.TempDir()), l.Addr().String(), "x", 0)
	s.Run()
	if s.Error() == "" || s.ServiceName() != "LMTP Server" {
		t.Errorf("Error() = %q, ServiceName() = %q", s.Error(), s.ServiceName())
	}
	s.Stop()
}

func TestStopBeforeRun(t *testing.T) {
	s := NewServer(newInbox(t, &fakeStorage{}, t.TempDir()), "127.0.0.1:0", "x", 0)
	s.Stop()
	done := make(chan struct{})
	go func() { defer close(done); s.Run() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("Run doesn't end")
	}
}

func TestNoContentInLogs(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f := start(t)
	f.storage.saveErr["alice@example.com"] = errors.New("down")
	const broken = "From: SECRET <<<\r\nDate: SECRET\r\nSubject: SECRET\r\nContent-Type: multipart/mixed; boundary=\"b\"\r\n\r\nSECRET\r\n"
	f.send(f.dial(), broken, "alice@example.com", "bob@example.com")
	attached := strings.ReplaceAll(withAttachment, "a.txt", "SECRET.txt")
	f.send(f.dial(), attached, "alice@example.com", "bob@example.com")
	if err := os.RemoveAll(f.attachments); err != nil {
		t.Fatal(err)
	}
	f.send(f.dial(), strings.ReplaceAll(attached, "See file", "Other text"), "bob@example.com")
	f.stop()
	if strings.Contains(out.String(), "SECRET") {
		t.Errorf("log: %s", out.String())
	}
	if !strings.Contains(out.String(), "alice@example.com") {
		t.Errorf("the failure isn't logged: %s", out.String())
	}
}
