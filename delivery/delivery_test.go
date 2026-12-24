package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/common"
)

const alice = "alice@example.com"

const withAttachment = "Subject: File\nContent-Type: multipart/mixed; boundary=\"b\"\n\n--b\nContent-Type: text/plain\n\ntext\n" +
	"--b\nContent-Type: text/plain; name=\"a.txt\"\nContent-Disposition: attachment; filename=\"a.txt\"\n\nattached\n--b--\n"

type fakeStorage struct {
	err         error
	email, id   string
	mail        *common.Mail
	hasDeadline bool
	calls       int
	deliver     func() error // instead of err
}

func (f *fakeStorage) HasEmail(ctx context.Context, email string) (bool, error) {
	_, f.hasDeadline = ctx.Deadline()
	return email == alice, f.err
}

func (f *fakeStorage) DeliverMail(ctx context.Context, email, id string, m *common.Mail) error {
	f.email, f.id, f.mail = email, id, m
	_, f.hasDeadline = ctx.Deadline()
	f.calls++
	if f.deliver != nil {
		return f.deliver()
	}
	return f.err
}

func count(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestInboxDeliver(t *testing.T) {
	down := errors.New("down")
	for _, tt := range []struct {
		name        string
		storage     error
		stored      bool
		err         error
		attachments int
	}{
		{"stored", nil, true, nil, 1},
		{"stored before", common.ErrMailExists, false, nil, 1}, // the stored mail has these attachments
		{"not stored", down, false, down, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage, dir := &fakeStorage{err: tt.storage}, filepath.Join(t.TempDir(), "attachments")
			inbox, err := NewInbox(storage, dir)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: "Alice@Example.com", Received: time.Now()})
			if stored != tt.stored || !errors.Is(err, tt.err) {
				t.Errorf("Deliver = %v, %v", stored, err)
			}
			if n := count(t, dir); n != tt.attachments {
				t.Errorf("%d attachments, want %d", n, tt.attachments)
			}
			if storage.email != alice || storage.id != MessageID(alice, []byte(withAttachment)) || storage.mail.Header.Subject != "File" || !storage.hasDeadline {
				t.Errorf("storage got %+v", storage)
			}
		})
	}
}

func TestInboxHasEmail(t *testing.T) {
	storage := &fakeStorage{}
	inbox, err := NewInbox(storage, "")
	if err != nil {
		t.Fatal(err)
	}
	if known, err := inbox.HasEmail(context.Background(), "Alice@Example.COM"); !known || err != nil || !storage.hasDeadline {
		t.Errorf("HasEmail = %v, %v", known, err)
	}
	if known, _ := inbox.HasEmail(context.Background(), "bob@example.com"); known {
		t.Error("an unknown address is accepted")
	}
	storage.err = errors.New("down")
	if _, err := inbox.HasEmail(context.Background(), alice); !errors.Is(err, storage.err) {
		t.Errorf("error = %v", err)
	}
}

type fakeReceiver struct {
	Receiver
	reconfigured int
}

func (f *fakeReceiver) Reconfigure() { f.reconfigured++ }

func TestReceiversReconfigure(t *testing.T) {
	a, b := &fakeReceiver{}, &fakeReceiver{}
	var scanner common.Scanner = Receivers{a, b}
	scanner.Reconfigure()
	if a.reconfigured != 1 || b.reconfigured != 1 {
		t.Errorf("reconfigured %d and %d times", a.reconfigured, b.reconfigured)
	}
}

// MongoDB refuses documents over 16 MB, postfix accepts messages of 25 MB.
func TestParseMessageLargeText(t *testing.T) {
	text := strings.Repeat("0123456789abcde\n", 17<<16)
	attachments := t.TempDir()
	m, err := parseMessage([]byte("Subject: large\n\n"+text), Envelope{Recipient: alice, Received: time.Now()}, attachments)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != MessageID(alice, []byte("Subject: large\n\n"+text)) {
		t.Errorf("ID = %q", m.ID)
	}
	if len(m.Mail.Body.PlainText) > 1000 || len(m.Mail.Body.Attachments) != 1 || m.Mail.Body.Attachments[0].FileName != "message.txt" {
		t.Fatalf("%d bytes of text, attachments %v", len(m.Mail.Body.PlainText), m.Mail.Body.Attachments)
	}
	if data, err := os.ReadFile(filepath.Join(attachments, m.Mail.Body.Attachments[0].Id)); err != nil || string(data) != text {
		t.Errorf("%d bytes in the attachment, want %d, %v", len(data), len(text), err)
	}
}

func TestMessageIDIgnoresCase(t *testing.T) {
	if MessageID("Alice@Example.com", nil) != MessageID(alice, nil) {
		t.Error("the same mail for the same inbox has two IDs")
	}
}

func newInbox(t *testing.T, storage Storage) (*Inbox, string) {
	t.Helper()
	dir := t.TempDir()
	inbox, err := NewInbox(storage, dir)
	if err != nil {
		t.Fatal(err)
	}
	return inbox, dir
}

func TestInboxKeepsID(t *testing.T) {
	storage := &fakeStorage{}
	inbox, _ := newInbox(t, storage)
	const id = "0123456789abcdef01234567"
	if _, err := inbox.Deliver(context.Background(), []byte("Subject: x\n\n"), Envelope{ID: id, Recipient: alice}); err != nil || storage.id != id {
		t.Errorf("stored as %q, %v", storage.id, err)
	}
}

func TestInboxStoresNothingWithoutAttachments(t *testing.T) {
	storage := &fakeStorage{}
	inbox, dir := newInbox(t, storage)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if stored, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}); stored || err == nil || storage.calls != 0 {
		t.Errorf("Deliver = %v, %v, %d calls", stored, err, storage.calls)
	}
}

func TestInboxCanceled(t *testing.T) {
	storage := &fakeStorage{}
	inbox, _ := newInbox(t, storage)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := inbox.Deliver(ctx, []byte(withAttachment), Envelope{Recipient: alice}); !errors.Is(err, context.Canceled) || storage.calls != 0 {
		t.Errorf("error = %v, %d calls", err, storage.calls)
	}
}

// Two attempts at once: the end of the failing one must not remove the
// attachments of the other one.
func TestInboxSameMailAtOnce(t *testing.T) {
	storage := &fakeStorage{}
	var running, stored int // race detector: only one attempt at a time
	storage.deliver = func() error {
		running++
		defer func() { running-- }()
		time.Sleep(time.Millisecond)
		if running != 1 {
			t.Error("the same mail is delivered twice at once")
		}
		switch {
		case storage.calls%2 == 1:
			return errors.New("down")
		case stored > 0:
			return common.ErrMailExists
		}
		stored++
		return nil
	}
	inbox, dir := newInbox(t, storage)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { _, _ = inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}) })
	}
	wg.Wait()
	id := storage.mail.Body.Attachments[0].Id
	if data, err := os.ReadFile(filepath.Join(dir, id)); err != nil || strings.TrimSpace(string(data)) != "attached" || count(t, dir) != 1 {
		t.Errorf("attachment %q, %v, %d files", data, err, count(t, dir))
	}
	if len(inbox.running) != 0 {
		t.Errorf("%d locks stay", len(inbox.running))
	}
}

func TestParseMessageLargeTextAndHTML(t *testing.T) {
	plain, html := strings.Repeat("0123456789abcde\n", 7<<16), "<p>"+strings.Repeat("0123456789abcde\n", 7<<16)+"</p>"
	raw := "Content-Type: multipart/alternative; boundary=\"b\"\n\n--b\nContent-Type: text/plain\n\n" + plain + "\n--b\nContent-Type: text/html\n\n" + html + "\n--b--\n"
	m, err := parseMessage([]byte(raw), Envelope{Recipient: alice}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range m.Mail.Body.Attachments {
		names = append(names, a.FileName)
	}
	if strings.Join(names, " ") != "message.txt message.html" || m.Mail.Body.RichText != "" || len(m.Mail.Body.PlainText) > 1000 {
		t.Errorf("attachments %v, %d and %d bytes of text", names, len(m.Mail.Body.PlainText), len(m.Mail.Body.RichText))
	}
}

// Nothing of a message without proper headers may disappear.
func TestParseMessageWithoutHeaders(t *testing.T) {
	for raw, want := range map[string]string{
		"  indented\nword: world\n":       "  indented\nword: world",
		"Subject: x\n \t\nnote: a body\n": "note: a body",
	} {
		m, err := parseMessage([]byte(raw), Envelope{Recipient: alice}, "")
		if err != nil || strings.TrimRight(m.Mail.Body.PlainText, "\n") != want {
			t.Errorf("%q: text %q, want %q, %v", raw, m.Mail.Body.PlainText, want, err)
		}
	}
}
