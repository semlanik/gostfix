package scanner

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"gostfix/delivery"
)

const alice = "alice@example.com"

var _ delivery.Receiver = (*MailScanner)(nil)

func mboxMail(subject, body string) string {
	return "From bob@example.org Mon Jan  1 10:00:00 2024\nFrom: bob@example.org\nTo: " + alice +
		"\nDate: Mon, 01 Jan 2024 10:00:00 +0000\nSubject: " + subject + "\n" + body + "\n"
}

const attachmentBody = "Content-Type: multipart/mixed; boundary=\"b\"\n\n--b\nContent-Type: text/plain\n\ntext\n" +
	"--b\nContent-Type: text/plain; name=\"a.txt\"\nContent-Disposition: attachment; filename=\"a.txt\"\n\nattached\n--b--\n"

func newScanner(t *testing.T, storage *fakeMailStorage, importer bool, attachments string) *MailScanner {
	t.Helper()
	inbox, err := delivery.NewInbox(storage, attachments, "")
	if err != nil {
		t.Fatal(err)
	}
	if importer {
		return NewMailImporter(storage, inbox)
	}
	ms, err := NewMailScanner(storage, inbox)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func run(t *testing.T, storage *fakeMailStorage, importer bool, attachments string) *MailScanner {
	t.Helper()
	ms := newScanner(t, storage, importer, attachments)
	ms.retryInterval = 50 * time.Millisecond
	done := make(chan struct{})
	go func() {
		defer close(done)
		ms.Run()
	}()
	t.Cleanup(func() {
		ms.Stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run doesn't end after Stop")
		}
	})
	return ms
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s", what)
		}
	}
}

func mailbox(t *testing.T, content string) (*fakeMailStorage, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), alice)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return newFakeMailStorage(map[string]string{alice: path}), path
}

func size(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

func files(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// The database refuses one of the mails for a while.
func TestFileStaysUntilEverythingIsStored(t *testing.T) {
	for _, mode := range []struct {
		name     string
		importer bool
		size     int64 // of the file afterwards, -1 if it's removed
	}{{"scanner", false, 0}, {"importer", true, -1}} {
		t.Run(mode.name, func(t *testing.T) {
			content := mboxMail("first", attachmentBody) + mboxMail("second", attachmentBody) + mboxMail("third", "\ntext\n")
			storage, path := mailbox(t, content)
			storage.setSaveErr(errors.New("down"), "second")
			attachments := t.TempDir()
			run(t, storage, mode.importer, attachments)

			eventually(t, "first mail", func() bool { return len(storage.mails()) == 1 })
			eventually(t, "more attempts", func() bool { n, _ := storage.counts(); return n >= 6 }) // two for each pass
			if got := size(path); got != int64(len(content)) {
				t.Fatalf("the file has %d bytes, want all %d", got, len(content))
			}
			if n := len(storage.mails()); n != 1 {
				t.Errorf("%d mails, want 1: the first error ends the work on the file", n)
			}

			storage.setSaveErr(nil)
			eventually(t, "all mails", func() bool { return len(storage.mails()) == 3 })
			eventually(t, "end of the file", func() bool { return size(path) == mode.size })
			for i, subject := range []string{"first", "second", "third"} {
				if m := storage.mails()[i]; m.mail.Header.Subject != subject || m.email != alice {
					t.Errorf("mail %d: %+v", i, m)
				}
			}
			if n := files(t, attachments); n != 2 {
				t.Errorf("%d attachments, want 2", n)
			}
		})
	}
}

// The second attempt fails already at the mail that the first one has stored.
func TestRetryKeepsAttachmentsOfStoredMail(t *testing.T) {
	storage, _ := mailbox(t, mboxMail("first", attachmentBody)+mboxMail("second", attachmentBody))
	storage.setSaveErr(errors.New("down"), "second")
	attachments := t.TempDir()
	run(t, storage, false, attachments)
	eventually(t, "first mail", func() bool { return len(storage.mails()) == 1 })
	storage.setSaveErr(errors.New("down"), "first", "second")
	before, _ := storage.counts()
	eventually(t, "retries", func() bool { n, _ := storage.counts(); return n >= before+3 })
	id := storage.mails()[0].mail.Body.Attachments[0].Id
	if data, err := os.ReadFile(filepath.Join(attachments, id)); err != nil || strings.TrimSpace(string(data)) != "attached" {
		t.Errorf("attachment of the stored mail: %q, %v", data, err)
	}
	if n := files(t, attachments); n != 1 {
		t.Errorf("%d attachments, want 1", n)
	}
}

func TestStopEndsDelivery(t *testing.T) {
	content := mboxMail("first", "\ntext\n")
	storage, path := mailbox(t, content)
	storage.block = make(chan struct{})
	ms := newScanner(t, storage, false, t.TempDir())
	done := make(chan struct{})
	go func() { defer close(done); ms.Run() }()
	<-storage.block
	ms.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run doesn't end")
	}
	if size(path) != int64(len(content)) {
		t.Error("the mail isn't in the file anymore")
	}
}

func TestImporterRemovesFiles(t *testing.T) {
	storage, path := mailbox(t, "")
	bob := filepath.Join(filepath.Dir(path), "bob@example.com")
	storage.maps["bob@example.com"] = bob
	if err := os.WriteFile(bob, []byte("no separator, but still somebody's mail\n"), 0644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(filepath.Dir(path), "carol@example.com")
	storage.maps["carol@example.com"] = missing
	ms := run(t, storage, true, t.TempDir())
	eventually(t, "end of the files", func() bool { return size(path) == -1 && size(bob) == -1 })
	if m := storage.mails(); len(m) != 1 || !strings.Contains(m[0].mail.Body.PlainText+m[0].mail.Header.From, "somebody") {
		t.Errorf("stored: %+v", m)
	}

	// Registration of a new address. ReadEmailMaps also updates the map of postfix.
	storage.mu.Lock()
	storage.maps["dave@example.com"] = filepath.Join(filepath.Dir(path), "dave@example.com")
	storage.mu.Unlock()
	_, before := storage.counts()
	ms.Reconfigure()
	eventually(t, "update of the addresses", func() bool { _, n := storage.counts(); return n > before })
	// The second one starts after the first one has finished.
	ms.Reconfigure()
	eventually(t, "end of the update", func() bool { _, n := storage.counts(); return n > before+1 })
	ms.Stop()
	if n := files(t, filepath.Dir(path)); n != 0 {
		t.Errorf("%d mailbox files, want none", n)
	}
	if ms.Error() != "" {
		t.Errorf("Error() = %q", ms.Error())
	}
}

func TestReadMbox(t *testing.T) {
	long := strings.Repeat("x", 11<<20) // the limit of message_size_limit is 25 MB
	first, second := mboxMail("first", "\n>From here\n"+long+"\n"), mboxMail("second", "\ntext\n")
	messages, err := readMbox(strings.NewReader(first+second), alice)
	if err != nil || len(messages) != 2 {
		t.Fatalf("%d messages, %v", len(messages), err)
	}
	m := messages[0]
	if strings.HasPrefix(string(m.raw), "From ") || !strings.Contains(string(m.raw), "\nFrom here\n"+long) {
		t.Errorf("separator or escape stays, or the long line is cut: %.200q", m.raw)
	}
	want := time.Date(2024, 1, 1, 10, 0, 0, 0, time.Local)
	if e := m.envelope; e.Sender != "bob@example.org" || e.Recipient != alice || !e.Received.Equal(want) || e.ID != delivery.MessageID(alice, []byte(first)) {
		t.Errorf("envelope: %+v", e)
	}
	if messages[1].envelope.ID != delivery.MessageID(alice, []byte(second)) {
		t.Error("the ID isn't the one of the bytes in the file")
	}

	failing := errors.New("bad sector")
	if _, err := readMbox(iotest.TimeoutReader(iotest.OneByteReader(strings.NewReader(second))), alice); err == nil {
		t.Error("a read error is ignored")
	}
	if _, err := readMbox(iotest.ErrReader(failing), alice); !errors.Is(err, failing) {
		t.Errorf("error = %v", err)
	}
	// The transport escapes such a line, older ones didn't.
	if messages, err := readMbox(strings.NewReader(mboxMail("x", "\nFrom\nnext\n")), alice); err != nil || len(messages) != 1 {
		t.Errorf("%d messages, %v, want 1", len(messages), err)
	}
	if messages, err := readMbox(strings.NewReader("\n\n"), alice); err != nil || len(messages) != 0 {
		t.Errorf("empty lines: %d messages, %v", len(messages), err)
	}
}

func TestScannerLogsNoContent(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	storage, path := mailbox(t, mboxMail("SECRET", strings.ReplaceAll(attachmentBody, "a.txt", "SECRET.txt")))
	storage.setSaveErr(errors.New("down"), "SECRET")
	ms := newScanner(t, storage, true, t.TempDir())
	ms.retryInterval = time.Hour
	done := make(chan struct{})
	go func() { defer close(done); ms.Run() }()
	eventually(t, "error", func() bool { return ms.Error() != "" })
	ms.Stop()
	<-done
	if strings.Contains(out.String(), "SECRET") || !strings.Contains(out.String(), alice) || size(path) <= 0 {
		t.Errorf("file %d bytes, log: %s", size(path), out.String())
	}
}
