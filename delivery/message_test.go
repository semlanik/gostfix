package delivery

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func messageTestLines(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n"))
}

func messageTestEnvelope() Envelope {
	return Envelope{
		ID:        "0123456789abcdef01234567",
		Sender:    "sender@example.org",
		Recipient: "alice@example.com",
		Received:  time.Unix(1700000000, 0),
	}
}

func messageTestMultipart(attachmentNames ...string) []byte {
	lines := []string{
		"From: Bob <bob@example.org>",
		"To: alice@example.com",
		"Date: Mon, 01 Jan 2024 10:00:00 +0000",
		"Subject: Hi",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="x"`,
		"",
		"--x",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"hello body",
	}
	for _, name := range attachmentNames {
		lines = append(lines,
			"--x",
			`Content-Type: text/plain; name="`+name+`"`,
			`Content-Disposition: attachment; filename="`+name+`"`,
			"Content-Transfer-Encoding: base64",
			"",
			base64.StdEncoding.EncodeToString([]byte("hello attachment")),
		)
	}
	lines = append(lines, "--x--", "")
	return messageTestLines(lines...)
}

func TestMessageID(t *testing.T) {
	env := messageTestEnvelope()
	raw := messageTestLines("Subject: Hi", "", "body")
	id := MessageID(env.Recipient, raw)

	if len(id) != 24 {
		t.Fatalf("MessageID length = %d, want 24", len(id))
	}
	if id != strings.ToLower(id) {
		t.Errorf("MessageID = %q, want lower-case hex", id)
	}
	decoded, err := hex.DecodeString(id)
	if err != nil {
		t.Fatalf("MessageID is not hex: %v", err)
	}
	if len(decoded) != 12 {
		t.Fatalf("decoded MessageID length = %d, want 12", len(decoded))
	}
	sum := sha256.Sum256([]byte(env.Recipient + "\x00" + string(raw)))
	want := hex.EncodeToString(sum[:12])
	if id != want {
		t.Errorf("MessageID = %q, want %q", id, want)
	}
	if other := MessageID("bob@example.com", raw); other == id {
		t.Errorf("MessageID did not change with recipient: %q", other)
	}
	if other := MessageID(env.Recipient, []byte("different raw message")); other == id {
		t.Errorf("MessageID did not change with raw message: %q", other)
	}
}

func TestParseMessageKeepsFromLines(t *testing.T) {
	env := messageTestEnvelope()
	raw := messageTestLines(
		"From: Bob <bob@example.org>",
		"To: alice@example.com",
		"Date: Mon, 01 Jan 2024 10:00:00 +0000",
		"Subject: Hi",
		"",
		"one",
		"From here on",
		">From quoted",
		"two",
	)
	msg, err := parseMessage(raw, env, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("parseMessage: %v", err)
	}
	if msg.Mail == nil || msg.Mail.Body == nil {
		t.Fatal("parseMessage returned no mail body")
	}
	for _, line := range []string{"one", "From here on", ">From quoted", "two"} {
		if !strings.Contains(msg.Mail.Body.PlainText, line) {
			t.Errorf("PlainText does not contain %q: %q", line, msg.Mail.Body.PlainText)
		}
	}
	if msg.Mail.Header.Subject != "Hi" {
		t.Errorf("Subject = %q, want Hi", msg.Mail.Header.Subject)
	}
	if msg.Mail.Header.Date != 1704103200 {
		t.Errorf("Date = %d, want 1704103200", msg.Mail.Header.Date)
	}
	if msg.ID != env.ID {
		t.Errorf("Message.ID = %q, want %q", msg.ID, env.ID)
	}
}

func TestParseMessageFillsHeaders(t *testing.T) {
	env := messageTestEnvelope()
	const validDate = "Mon, 01 Jan 2024 10:00:00 +0000"
	tests := []struct {
		name     string
		raw      []byte
		wantFrom string
		wantTo   string
		wantDate int64
	}{
		{
			name:     "missing To",
			raw:      messageTestLines("From: sender@example.org", "Date: "+validDate, "Subject: Hi", "", "body"),
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: 1704103200,
		},
		{
			name:     "missing Date",
			raw:      messageTestLines("From: sender@example.org", "To: alice@example.com", "Subject: Hi", "", "body"),
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: env.Received.Unix(),
		},
		{
			name:     "invalid Date",
			raw:      messageTestLines("From: sender@example.org", "To: alice@example.com", "Date: nonsense", "Subject: Hi", "", "body"),
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: env.Received.Unix(),
		},
		{
			name:     "missing From",
			raw:      messageTestLines("To: alice@example.com", "Date: "+validDate, "Subject: Hi", "", "body"),
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: 1704103200,
		},
		{
			name:     "only Subject",
			raw:      messageTestLines("Subject: Hi", "", "body"),
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: env.Received.Unix(),
		},
		{
			name:     "empty",
			raw:      nil,
			wantFrom: env.Sender,
			wantTo:   env.Recipient,
			wantDate: env.Received.Unix(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := parseMessage(tc.raw, env, t.TempDir(), nil)
			if err != nil {
				t.Fatalf("parseMessage: %v", err)
			}
			if msg.Mail == nil || msg.Mail.Header == nil {
				t.Fatal("parseMessage returned no mail header")
			}
			if msg.Mail.Header.From != tc.wantFrom {
				t.Errorf("From = %q, want %q", msg.Mail.Header.From, tc.wantFrom)
			}
			if msg.Mail.Header.To != tc.wantTo {
				t.Errorf("To = %q, want %q", msg.Mail.Header.To, tc.wantTo)
			}
			if msg.Mail.Header.Date != tc.wantDate {
				t.Errorf("Date = %d, want %d", msg.Mail.Header.Date, tc.wantDate)
			}
			if tc.name == "empty" && msg.Mail.Body == nil {
				t.Error("empty message has nil Body")
			}
		})
	}
}

func TestParseMessageBrokenBody(t *testing.T) {
	raw := messageTestLines(
		`Content-Type: multipart/mixed; boundary="x"`,
		"",
		"just text",
	)
	msg, err := parseMessage(raw, messageTestEnvelope(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("parseMessage: %v", err)
	}
	if msg.Mail == nil || msg.Mail.Body == nil {
		t.Fatal("parseMessage returned no mail body")
	}
	if !strings.Contains(msg.Mail.Body.PlainText, "just text") &&
		!strings.Contains(msg.Mail.Body.RichText, "just text") {
		t.Errorf("broken body was not preserved: PlainText=%q RichText=%q", msg.Mail.Body.PlainText, msg.Mail.Body.RichText)
	}
}

// Outlook writes such parts. The source of the message was shown as its text once.
func TestParseMessageBoundaryOfPart(t *testing.T) {
	raw := messageTestLines(
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="outer"`,
		"",
		"--outer",
		`Content-Type: text/html; boundary="inner"; charset="UTF-8"; type="multipart/alternative"`,
		"",
		"<p>An HTML section</p>",
		"--outer--",
		"")
	m, err := parseMessage(raw, messageTestEnvelope(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if body := m.Mail.Body; body.PlainText != "An HTML section" || !strings.Contains(body.RichText, "<p>An HTML section</p>") {
		t.Errorf("text %q, HTML %q", body.PlainText, body.RichText)
	}
}

func TestParseMessageAttachments(t *testing.T) {
	env := messageTestEnvelope()
	dir := t.TempDir()
	raw := messageTestMultipart("note.txt")
	msg, err := parseMessage(raw, env, dir, nil)
	if err != nil {
		t.Fatalf("parseMessage: %v", err)
	}
	if msg.Mail == nil || msg.Mail.Body == nil {
		t.Fatal("parseMessage returned no mail body")
	}
	attachments := msg.Mail.Body.Attachments
	if len(attachments) != 1 {
		t.Fatalf("attachment count = %d, want 1", len(attachments))
	}
	attachment := attachments[0]
	if attachment.FileName != "note.txt" {
		t.Errorf("FileName = %q, want note.txt", attachment.FileName)
	}
	sum := sha256.Sum256([]byte(env.ID + "/0"))
	wantID := hex.EncodeToString(sum[:16])
	if attachment.Id != wantID {
		t.Errorf("attachment Id = %q, want %q", attachment.Id, wantID)
	}
	data, err := os.ReadFile(filepath.Join(dir, attachment.Id))
	if err != nil {
		t.Fatalf("read attachment: %v", err)
	}
	if string(data) != "hello attachment" {
		t.Errorf("attachment content = %q, want hello attachment", data)
	}

	again, err := parseMessage(raw, env, dir, nil)
	if err != nil {
		t.Fatalf("second parseMessage: %v", err)
	}
	if again.Mail == nil || again.Mail.Body == nil || len(again.Mail.Body.Attachments) != 1 {
		t.Fatal("second parseMessage did not return one attachment")
	}
	if again.Mail.Body.Attachments[0].Id != attachment.Id {
		t.Errorf("second attachment Id = %q, want %q", again.Mail.Body.Attachments[0].Id, attachment.Id)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read attachments directory: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("attachments directory has %d entries, want 1", len(entries))
	}
}

func TestDiscard(t *testing.T) {
	env := messageTestEnvelope()
	dir := t.TempDir()
	msg, err := parseMessage(messageTestMultipart("note.txt"), env, dir, nil)
	if err != nil {
		t.Fatalf("parseMessage: %v", err)
	}
	msg.discard(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read attachments directory: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("attachments directory has %d entries after Discard, want 0", len(entries))
	}
	msg.discard(dir)
}

func TestParseMessageAttachmentError(t *testing.T) {
	env := messageTestEnvelope()
	parent := t.TempDir()
	missing := filepath.Join(parent, "missing")
	_, err := parseMessage(messageTestMultipart("note.txt", "other.txt"), env, missing, nil)
	if err == nil {
		t.Error("parseMessage succeeded with a missing attachments directory")
	}
	entries, readErr := os.ReadDir(parent)
	if readErr != nil {
		t.Fatalf("read parent directory: %v", readErr)
	}
	if len(entries) != 0 {
		t.Errorf("parent directory has %d entries after error, want 0", len(entries))
	}
}

func TestParseMessageLogsNothing(t *testing.T) {
	var buffer bytes.Buffer
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	raw := messageTestLines(
		"From: SECRET <<<",
		"Date: SECRET",
		`Content-Type: multipart/mixed; boundary="x"`,
		"",
		"SECRET body",
		"--x",
		`Content-Type: text/plain; name="SECRET.txt"`,
		`Content-Disposition: attachment; filename="SECRET.txt"`,
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte("SECRET attachment")),
	)
	_, err := parseMessage(raw, messageTestEnvelope(), t.TempDir(), nil)
	if err != nil {
		t.Errorf("parseMessage: %v", err)
	}
	if strings.Contains(buffer.String(), "SECRET") {
		t.Errorf("log output contains sensitive message data: %q", buffer.String())
	}
}

// The second attachment can't be written, so the first one must not stay.
func TestParseMessageRollsBack(t *testing.T) {
	env, dir := messageTestEnvelope(), t.TempDir()
	sum := sha256.Sum256([]byte(env.ID + "/1"))
	blocked := hex.EncodeToString(sum[:16])
	if err := os.Mkdir(filepath.Join(dir, blocked), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, blocked, "x"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseMessage(messageTestMultipart("note.txt", "other.txt"), env, dir, nil); err == nil {
		t.Error("no error")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != blocked {
		t.Errorf("files: %v, %v", entries, err)
	}
}
