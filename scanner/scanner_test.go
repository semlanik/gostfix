/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package scanner

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/delivery"
	"gostfix/mailcrypt"
)

type savedMail struct {
	email string
	id    string
	mail  *common.Mail
}

// fakeMailStorage refuses an ID that it has, like the database.
type fakeMailStorage struct {
	mu      sync.Mutex
	emails  []string
	maps    map[string]string
	mapsErr error
	saveErr map[string]error // by subject
	block   chan struct{}    // closed when a delivery waits for its end, nil: none waits
	saved   []savedMail
	savedCh chan savedMail

	attempts, reads int // of DeliverMail and ReadEmailMaps
}

func newFakeMailStorage(maps map[string]string) *fakeMailStorage {
	var emails []string
	for k := range maps {
		emails = append(emails, k)
	}
	return &fakeMailStorage{
		emails:  emails,
		maps:    maps,
		savedCh: make(chan savedMail, 16),
	}
}

func (f *fakeMailStorage) GetAllEmails() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.emails...), nil
}

func (f *fakeMailStorage) ReadEmailMaps() (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.mapsErr != nil {
		return nil, f.mapsErr
	}
	out := make(map[string]string, len(f.maps))
	for k, v := range f.maps {
		out[k] = v
	}
	return out, nil
}

func (f *fakeMailStorage) HasEmail(context.Context, string) (bool, error) { return true, nil }

func (f *fakeMailStorage) HasMail(_ context.Context, _, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.saved {
		if s.id == id {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeMailStorage) DeliveryKey(context.Context, string) (*mailcrypt.MailboxKey, error) {
	return nil, nil
}

func (f *fakeMailStorage) DeliverMail(ctx context.Context, email, id string, m *common.Mail, _ *mailcrypt.MailboxKey) error {
	if f.block != nil {
		close(f.block)
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts++
	if err := f.saveErr[m.Header.Subject]; err != nil {
		return err
	}
	for _, s := range f.saved {
		if s.id == id {
			return common.ErrMailExists
		}
	}
	sm := savedMail{email: email, id: id, mail: m}
	f.saved = append(f.saved, sm)
	select {
	case f.savedCh <- sm:
	default:
	}
	return nil
}

// setSaveErr refuses the mails with these subjects from now on.
func (f *fakeMailStorage) setSaveErr(err error, subjects ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveErr = map[string]error{}
	for _, subject := range subjects {
		f.saveErr[subject] = err
	}
}

// counts returns the calls of DeliverMail and ReadEmailMaps.
func (f *fakeMailStorage) counts() (attempts, reads int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts, f.reads
}

func (f *fakeMailStorage) mails() []savedMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]savedMail(nil), f.saved...)
}

// parseMbox delivers everything in a mailbox file of bob@example.com.
func parseMbox(t *testing.T, text, attachments string) []*common.Mail {
	t.Helper()
	messages, err := readMbox(strings.NewReader(text), "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	storage := newFakeMailStorage(nil)
	inbox, err := delivery.NewInbox(storage, attachments, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range messages {
		if _, err := inbox.Deliver(context.Background(), m.raw, m.envelope); err != nil {
			t.Fatal(err)
		}
	}
	var mails []*common.Mail
	for _, saved := range storage.mails() {
		mails = append(mails, saved.mail)
	}
	return mails
}

func TestParseReader_MultiplePlainAndEncodedHeaders(t *testing.T) {
	subjB64 := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("Hello ")) + "?= =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("World")) + "?="
	mbox := strings.Join([]string{
		"From alice@example.com Mon Jan  1 10:00:00 2025",
		`From: "Alice" <alice@example.com>`,
		"To: bob@example.com",
		"Cc: carol@example.com",
		"Date: Mon, 01 Jan 2025 10:00:00 +0000",
		"Subject: " + subjB64,
		"Content-Type: text/plain; charset=utf-8",
		"",
		"First message body line 1.",
		"Line 2.",
		"From dave@example.com Mon Jan  1 11:00:00 2025",
		"From: dave@example.com",
		"X-Original-To: bob@example.com",
		"Date: Mon, 01 Jan 2025 11:00:00 +0000",
		"Subject: =?UTF-8?Q?Second_Mail?=",
		" folded",
		"",
		"Second body.",
		"From incomplete@example.com Mon Jan  1 12:00:00 2025",
		"From: incomplete@example.com",
		"",
		"Missing To and Date headers.",
	}, "\n")

	mails := parseMbox(t, mbox, "")
	if len(mails) != 3 {
		t.Fatalf("len(mails) = %d, want 3", len(mails))
	}
	// Postfix has accepted it, so it may not disappear.
	if m := mails[2]; m.Header.To != "bob@example.com" || m.Header.Date == 0 || !strings.Contains(m.Body.PlainText, "Missing To") {
		t.Errorf("incomplete mail: %v", m)
	}

	if mails[0].Header.From != `"Alice" <alice@example.com>` {
		t.Errorf("mail[0].From = %q", mails[0].Header.From)
	}
	if mails[0].Header.To != "bob@example.com" || mails[0].Header.Cc != "carol@example.com" {
		t.Errorf("mail[0] To/Cc = %q / %q", mails[0].Header.To, mails[0].Header.Cc)
	}
	if mails[0].Header.Subject != "Hello World" {
		t.Errorf("mail[0].Subject = %q, want %q", mails[0].Header.Subject, "Hello World")
	}
	if !strings.Contains(mails[0].Body.PlainText, "First message body line 1.") {
		t.Errorf("mail[0].PlainText = %q", mails[0].Body.PlainText)
	}

	if mails[1].Header.To != "bob@example.com" {
		t.Errorf("mail[1].To (from X-Original-To) = %q", mails[1].Header.To)
	}
	if mails[1].Header.Subject != "Second Mail folded" {
		t.Errorf("mail[1].Subject = %q", mails[1].Header.Subject)
	}
}

func TestParseReader_MultipartWithAttachment(t *testing.T) {
	attachDir := t.TempDir()
	attContent := "hello attachment bytes"
	attB64 := base64.StdEncoding.EncodeToString([]byte(attContent))

	mbox := strings.Join([]string{
		"From sender@example.com Tue Jan  2 08:00:00 2025",
		"From: sender@example.com",
		"To: recv@example.com",
		"Date: Tue, 02 Jan 2025 08:00:00 +0000",
		"Subject: Multipart Test",
		`Content-Type: multipart/mixed; boundary="BOUNDARY123"`,
		"",
		"--BOUNDARY123",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Plain part here.",
		"--BOUNDARY123",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>HTML part here.</p>",
		"--BOUNDARY123",
		`Content-Type: text/plain; name="note.txt"`,
		`Content-Disposition: attachment; filename="note.txt"`,
		"Content-Transfer-Encoding: base64",
		"",
		attB64,
		"--BOUNDARY123--",
		"",
	}, "\n")

	mails := parseMbox(t, mbox, attachDir)
	if len(mails) != 1 {
		t.Fatalf("len(mails) = %d, want 1", len(mails))
	}

	m := mails[0]
	if !strings.Contains(m.Body.PlainText, "Plain part here.") {
		t.Errorf("PlainText = %q", m.Body.PlainText)
	}
	if !strings.Contains(m.Body.RichText, "<p>HTML part here.</p>") {
		t.Errorf("RichText = %q", m.Body.RichText)
	}
	if len(m.Body.Attachments) != 1 {
		t.Fatalf("len(Attachments) = %d, want 1", len(m.Body.Attachments))
	}
	att := m.Body.Attachments[0]
	if att.FileName != "note.txt" {
		t.Errorf("Attachment FileName = %q, want note.txt", att.FileName)
	}
	savedBytes, err := os.ReadFile(filepath.Join(attachDir, att.Id))
	if err != nil {
		t.Fatalf("ReadFile attachment: %v", err)
	}
	if string(savedBytes) != attContent {
		t.Errorf("attachment content = %q, want %q", string(savedBytes), attContent)
	}
}

func TestMailScannerLifecycleAndWatch(t *testing.T) {
	dir := t.TempDir()
	mboxPath := filepath.Join(dir, "alice@example.com")
	attachDir := filepath.Join(dir, "attachments")

	initialMsg := strings.Join([]string{
		"From init@example.com Wed Jan  3 09:00:00 2025",
		"From: init@example.com",
		"To: alice@example.com",
		"Date: Wed, 03 Jan 2025 09:00:00 +0000",
		"Subject: Initial",
		"",
		"Initial mail",
		"",
	}, "\n")
	if err := os.WriteFile(mboxPath, []byte(initialMsg), 0644); err != nil {
		t.Fatalf("write initial mbox: %v", err)
	}

	storage := newFakeMailStorage(map[string]string{
		"alice@example.com": mboxPath,
	})

	ms := newScanner(t, storage, false, attachDir)
	if ms.ServiceName() != "Mail Scanner" {
		t.Errorf("ServiceName() = %q", ms.ServiceName())
	}
	if !ms.checkEmailRegistered("alice@example.com") || ms.checkEmailRegistered("nobody@example.com") {
		t.Error("checkEmailRegistered returned unexpected result")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		ms.Run()
	}()

	// Expect initial message parsed & saved
	select {
	case got := <-storage.savedCh:
		if got.email != "alice@example.com" || got.mail.Header.Subject != "Initial" {
			t.Errorf("unexpected initial saved mail: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial mail scan")
	}

	// Write a second message to trigger fsnotify.Write
	liveMsg := strings.Join([]string{
		"From live@example.com Wed Jan  3 10:00:00 2025",
		"From: live@example.com",
		"To: alice@example.com",
		"Date: Wed, 03 Jan 2025 10:00:00 +0000",
		"Subject: LiveEvent",
		"",
		"Arrived via fsnotify",
		"",
	}, "\n")
	if err := os.WriteFile(mboxPath, []byte(liveMsg), 0644); err != nil {
		t.Fatalf("write live mbox: %v", err)
	}

	select {
	case got := <-storage.savedCh:
		if got.mail.Header.Subject != "LiveEvent" {
			t.Errorf("unexpected live mail subject: %q", got.mail.Header.Subject)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fsnotify mail scan")
	}

	// Reconfigure signal and clean Stop
	ms.Reconfigure()
	ms.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("MailScanner did not stop cleanly")
	}
	if ms.Error() != "" {
		t.Errorf("unexpected scanner Error(): %q", ms.Error())
	}
}

// The database may start after gostfix.
func TestMailScannerRepeatsReconfigure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alice@example.com")
	storage := newFakeMailStorage(map[string]string{"alice@example.com": path})
	storage.mapsErr = errors.New("db unavailable")
	ms := run(t, storage, false, t.TempDir())
	eventually(t, "the error", func() bool { return ms.Error() == "db unavailable" })

	storage.mu.Lock()
	storage.mapsErr = nil
	storage.mu.Unlock()
	eventually(t, "the mailbox file", func() bool { _, err := os.Stat(path); return err == nil && ms.Error() == "" })
}

// The transport adds ">" to body lines that look like the start of a message.
func TestParseReaderRestoresEscapedLines(t *testing.T) {
	message := "From a@example.com Mon Jan  1 10:00:00 2025\nFrom: a@example.com\nTo: b@example.com\nDate: Mon, 01 Jan 2025 10:00:00 +0000\n\n" +
		">From Alice\n>>From Bob\n>From\n> From Carol\n>Fromage\n"
	mails := parseMbox(t, message+strings.Replace(message, "10:00:00 2025", "10:00:01 2025", 1), t.TempDir())
	if len(mails) != 2 {
		t.Fatalf("%d mails, want 2", len(mails))
	}
	for _, m := range mails {
		if want := "From Alice\n>From Bob\nFrom\n> From Carol\n>Fromage"; strings.TrimSpace(m.Body.PlainText) != want {
			t.Errorf("body = %q, want %q", m.Body.PlainText, want)
		}
	}
}
