package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/config"
	"gostfix/mailcrypt"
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
	stored      bool         // HasMail
	hasErr      error        // of HasMail
	key         func() (*mailcrypt.MailboxKey, error)
	used        *mailcrypt.MailboxKey
}

func (f *fakeStorage) HasEmail(ctx context.Context, email string) (bool, error) {
	_, f.hasDeadline = ctx.Deadline()
	return email == alice, f.err
}

func (f *fakeStorage) HasMail(context.Context, string, string) (bool, error) {
	return f.stored, f.hasErr
}

func (f *fakeStorage) DeliveryKey(context.Context, string) (*mailcrypt.MailboxKey, error) {
	if f.key == nil {
		return nil, nil
	}
	return f.key()
}

func (f *fakeStorage) DeliverMail(ctx context.Context, email, id string, m *common.Mail, key *mailcrypt.MailboxKey) error {
	f.email, f.id, f.mail, f.used = email, id, m, key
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
			inbox, err := NewInbox(storage, dir, "")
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
	inbox, err := NewInbox(storage, "", "")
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
	m, err := parseMessage([]byte("Subject: large\n\n"+text), Envelope{Recipient: alice, Received: time.Now()}, attachments, nil)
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
	inbox, err := NewInbox(storage, dir, "")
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
		storage.stored = true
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

// With a key only encrypted files are written, and old ones don't stay.
func TestInboxEncrypts(t *testing.T) {
	account := mailcrypt.NewAccountKey()
	pair := func() (*mailcrypt.MailboxKey, *mailcrypt.PrivateKey) {
		t.Helper()
		public, err := account.NewMailboxKey(alice, alice)
		if err != nil {
			t.Fatal(err)
		}
		private, err := account.OpenMailboxKey(alice, alice, public)
		if err != nil {
			t.Fatal(err)
		}
		return &public, private
	}
	first, firstPrivate := pair()
	second, secondPrivate := pair()
	id := attachmentIDOf(MessageID(alice, []byte(withAttachment)))

	for _, tt := range []struct {
		name    string
		keys    []*mailcrypt.MailboxKey // of each attempt
		private *mailcrypt.PrivateKey
	}{
		{"on", []*mailcrypt.MailboxKey{first}, firstPrivate},
		{"turned on meanwhile", []*mailcrypt.MailboxKey{nil, first}, firstPrivate},
		{"turned off meanwhile", []*mailcrypt.MailboxKey{first, nil}, nil},
		{"another key", []*mailcrypt.MailboxKey{first, second}, secondPrivate},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage := &fakeStorage{}
			inbox, dir := newInbox(t, storage)
			// Left by an attempt that was interrupted.
			for _, sealed := range []bool{true, false} {
				if err := os.WriteFile(filepath.Join(dir, mailcrypt.FileName(id, sealed)), []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			storage.key = func() (*mailcrypt.MailboxKey, error) { return tt.keys[storage.calls], nil }
			storage.deliver = func() error {
				if storage.calls < len(tt.keys) {
					return common.ErrKeyChanged
				}
				return nil
			}
			if stored, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}); err != nil || !stored {
				t.Fatalf("Deliver = %v, %v", stored, err)
			}
			if storage.used != tt.keys[len(tt.keys)-1] || len(storage.mail.Body.Attachments) != 1 || storage.mail.Body.Attachments[0].Id != id || storage.mail.Body.PlainText == "" {
				t.Errorf("storage got %+v", storage)
			}
			content, err := os.ReadFile(filepath.Join(dir, mailcrypt.FileName(id, tt.private != nil)))
			if err == nil && tt.private != nil {
				content, err = tt.private.Open(mailcrypt.AttachmentOf(id), content)
			}
			if err != nil || strings.TrimSpace(string(content)) != "attached" || count(t, dir) != 1 {
				t.Errorf("attachment %q, %v, %d files", content, err, count(t, dir))
			}
		})
	}
}

func attachmentIDOf(mail string) string {
	hash := sha256.Sum256([]byte(mail + "/0"))
	return hex.EncodeToString(hash[:16])
}

func TestInboxFailures(t *testing.T) {
	down := errors.New("down")
	for _, tt := range []struct {
		name         string
		storage      fakeStorage
		err          error
		calls, files int
	}{
		{"stored before", fakeStorage{stored: true}, nil, 0, 0},
		{"unknown whether it's stored", fakeStorage{hasErr: down}, down, 0, 0},
		// Not stored readable by mistake.
		{"unknown key", fakeStorage{key: func() (*mailcrypt.MailboxKey, error) { return nil, down }}, down, 0, 0},
		{"key changes all the time", fakeStorage{err: common.ErrKeyChanged}, common.ErrKeyChanged, keyAttempts, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inbox, dir := newInbox(t, &tt.storage)
			if stored, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}); stored || !errors.Is(err, tt.err) {
				t.Errorf("Deliver = %v, %v", stored, err)
			}
			if tt.storage.calls != tt.calls || count(t, dir) != tt.files {
				t.Errorf("%d calls, %d files", tt.storage.calls, count(t, dir))
			}
		})
	}
	for name, after := range map[string]func(*fakeStorage){
		"stored in spite of the error": func(f *fakeStorage) { f.stored = true },
		"nobody knows":                 func(f *fakeStorage) { f.hasErr = down },
	} {
		t.Run(name, func(t *testing.T) {
			storage := &fakeStorage{}
			storage.deliver = func() error { after(storage); return down }
			inbox, dir := newInbox(t, storage)
			if _, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}); !errors.Is(err, down) || count(t, dir) != 1 {
				t.Errorf("error %v, %d files: the mail may need its attachment", err, count(t, dir))
			}
		})
	}
}

// A changed key means that nothing was stored, even if the database doesn't
// answer afterwards. The readable file must not stay.
func TestInboxKeyChangedThenDown(t *testing.T) {
	storage := &fakeStorage{}
	storage.deliver = func() error { storage.hasErr = errors.New("down"); return common.ErrKeyChanged }
	inbox, dir := newInbox(t, storage)
	if _, err := inbox.Deliver(context.Background(), []byte(withAttachment), Envelope{Recipient: alice}); !errors.Is(err, common.ErrKeyChanged) || count(t, dir) != 0 {
		t.Errorf("error %v, %d files", err, count(t, dir))
	}
}

func TestNewInboxRemovesUnfinishedFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"abc.tmp", "abc.sealed", "abc"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewInbox(&fakeStorage{}, dir, ""); err != nil || count(t, dir) != 2 {
		t.Errorf("%v, %d files", err, count(t, dir))
	}
}

func TestParseMessageLargeTextAndHTML(t *testing.T) {
	plain, html := strings.Repeat("0123456789abcde\n", 7<<16), "<p>"+strings.Repeat("0123456789abcde\n", 7<<16)+"</p>"
	raw := "Content-Type: multipart/alternative; boundary=\"b\"\n\n--b\nContent-Type: text/plain\n\n" + plain + "\n--b\nContent-Type: text/html\n\n" + html + "\n--b--\n"
	m, err := parseMessage([]byte(raw), Envelope{Recipient: alice}, t.TempDir(), nil)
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
		m, err := parseMessage([]byte(raw), Envelope{Recipient: alice}, "", nil)
		if err != nil || strings.TrimRight(m.Mail.Body.PlainText, "\n") != want {
			t.Errorf("%q: text %q, want %q, %v", raw, m.Mail.Body.PlainText, want, err)
		}
	}
}

// addressStorage has mailboxes by address.
type addressStorage struct {
	fakeStorage
	mailboxes map[string]bool
}

func (f *addressStorage) HasEmail(_ context.Context, email string) (bool, error) {
	return f.mailboxes[email], f.err
}

func TestExtensionOfRecipient(t *testing.T) {
	const extended = "alice+Shop@example.com"
	for _, tt := range []struct {
		delimiters string
		mailboxes  []string
		want       string
	}{
		{"+", []string{alice}, alice},
		{"+", []string{alice, "alice+shop@example.com"}, "alice+shop@example.com"},
		{"", []string{alice}, ""},
		{"-", []string{alice}, ""},
		{"+", nil, ""},
	} {
		storage := &addressStorage{mailboxes: map[string]bool{}}
		for _, email := range tt.mailboxes {
			storage.mailboxes[email] = true
		}
		inbox, err := NewInbox(storage, "", tt.delimiters)
		if err != nil {
			t.Fatal(err)
		}
		if known, err := inbox.HasEmail(t.Context(), extended); err != nil || known != (tt.want != "") {
			t.Errorf("%+v: HasEmail = %v, %v", tt, known, err)
		}
		if config.StripExtension(extended, tt.delimiters) == extended {
			continue // the storage refuses it
		}
		raw := []byte("Subject: x\n\ntext\n")
		stored, err := inbox.Deliver(t.Context(), raw, Envelope{Recipient: extended})
		if stored != (tt.want != "") || (err == nil) != stored || storage.email != tt.want {
			t.Errorf("%+v: stored %v in %q, %v", tt, stored, storage.email, err)
		}
		// A repeated delivery is noticed even if the mailbox is another one now.
		if stored && storage.id != MessageID(strings.ToLower(extended), raw) {
			t.Errorf("%+v: id %s", tt, storage.id)
		}
	}
	storage := &addressStorage{fakeStorage: fakeStorage{err: errors.New("down")}}
	inbox, _ := NewInbox(storage, "", "+")
	if _, err := inbox.HasEmail(t.Context(), extended); err == nil {
		t.Error("an error of the database looks like an unknown recipient")
	}
	if _, err := inbox.Deliver(t.Context(), nil, Envelope{Recipient: extended}); err == nil {
		t.Error("Deliver without a database succeeded")
	}
}
