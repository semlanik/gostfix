package wizard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// noServers hides the other servers of this machine from the form.
func init() { PortAnswers = func(int) bool { return false } }

func answers(lines ...string) (FormIO, *bytes.Buffer) {
	var out bytes.Buffer
	return FormIO{In: strings.NewReader(strings.Join(lines, "\n") + "\n"), Out: &out, Accessible: true}, &out
}

func TestAskOptionsContainerLetsEncrypt(t *testing.T) {
	letsEncrypt(t)
	o := DefaultOptions()
	o.DataDir = t.TempDir()
	o.SourceDir = t.TempDir()
	fio, out := answers(
		"Example.com", "example.com", // upper case is refused and asked again
		"",           // host name: mail.example.com
		"1",          // direct access
		"25", "8443", // 25 is the mail server
		"", "", // all addresses, port 587 is open
		"1", // MongoDB container
		"",  // generate its password
		"2", // many mailboxes
		"2", // mailbox files
		"2", // no encrypted mailboxes
		"bob@other.org", "alice@example.com",
		"Alice A",
		"short", "alice-password", "different", "alice-password",
		"info@example.com, sales@example.com",
		"1", // Let's Encrypt
		"n", // not the staging server
		"admin@example.org", "y",
		"", // certbot uses port 80 itself
	)
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	generated, err := o.FillPasswords()
	if err != nil || generated {
		t.Fatalf("FillPasswords = %v, %v", generated, err)
	}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if o.Domain != "example.com" || o.Hostname != "mail.example.com" || o.WebPort != 8443 {
		t.Errorf("server = %q %q %d", o.Domain, o.Hostname, o.WebPort)
	}
	if o.Mongo.Mode != MongoContainer || len(o.Mongo.Password) != generatedPasswordLength {
		t.Errorf("mongo = %+v", o.Mongo)
	}
	if !o.ForbidEncryption || !strings.Contains(o.Summary(), "users can't encrypt mailboxes") {
		t.Errorf("forbid encryption = %v\n%s", o.ForbidEncryption, o.Summary())
	}
	if o.Delivery != DeliveryFile {
		t.Errorf("delivery = %q", o.Delivery)
	}
	if o.MailboxMode != MailboxMultiple || !slices.Equal(o.User.ExtraEmails, []string{"info@example.com", "sales@example.com"}) {
		t.Errorf("mailboxes = %s %v", o.MailboxMode, o.User.ExtraEmails)
	}
	if o.User.Email != "alice@example.com" || o.User.FullName != "Alice A" || o.User.Password != "alice-password" {
		t.Errorf("user = %+v", o.User)
	}
	if o.Cert.Mode != CertLetsEncrypt || o.Cert.Email != "admin@example.org" || !o.Cert.AgreeTOS || o.Cert.Staging || o.Cert.Name+o.Cert.Webroot != "" {
		t.Errorf("cert = %+v", o.Cert)
	}
	if strings.Contains(o.Summary(), "alice-password") || strings.Contains(o.Summary(), o.Mongo.Password) {
		t.Error("the summary shows a password")
	}
}

func TestAskOptionsExternalFiles(t *testing.T) {
	certDir := t.TempDir()
	cert, key, err := GenerateSelfSigned("mx.example.com", "example.com", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(certDir, "c.pem"), filepath.Join(certDir, "k.pem")
	if err := errors.Join(os.WriteFile(certFile, cert, 0600), os.WriteFile(keyFile, key, 0600)); err != nil {
		t.Fatal(err)
	}

	o := DefaultOptions()
	o.DataDir = t.TempDir()
	o.SourceDir = t.TempDir()
	fio, out := answers(
		"example.com", "mx.example.com", "", "", "", "",
		"2", "mongodb://localhost", "localhost", "27018", "root", "p@ss:word",
		"1", "", "", "",
		"alice@example.com", "", "", "",
		"2", filepath.Join(certDir, "missing"), certFile, certFile, keyFile,
	)
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if generated, err := o.FillPasswords(); err != nil || !generated || len(o.User.Password) != generatedPasswordLength {
		t.Errorf("FillPasswords = %v, %v, %q", generated, err, o.User.Password)
	}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if o.Mongo != (MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27018, User: "root", Password: "p@ss:word"}) {
		t.Errorf("mongo = %+v", o.Mongo)
	}
	if o.WebPort != 443 || o.MailboxMode != MailboxSingle || o.Delivery != DeliveryLMTP || o.Cert.CertFile != certFile || o.Cert.KeyFile != keyFile {
		t.Errorf("options = %+v", o)
	}
	if !strings.Contains(o.Summary(), "host.docker.internal") {
		t.Errorf("the summary doesn't mention the rewritten address:\n%s", o.Summary())
	}
}

func TestAskOptionsKeepsPreviousAnswers(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27018, User: "root", Password: "stored"}
	o.User.Password = ""
	o.MarkUserCreated()
	want := o

	// Neither a password of the existing user nor more mailboxes are asked.
	fio, out := answers(slices.Repeat([]string{""}, 17)...)
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if generated, err := o.FillPasswords(); generated || err != nil {
		t.Errorf("FillPasswords = %v, %v", generated, err)
	}
	if o.Mongo != want.Mongo || o.Domain != want.Domain || o.Hostname != want.Hostname || o.User.Email != want.User.Email || o.Cert != want.Cert {
		t.Errorf("got  %+v\nwant %+v", o, want)
	}
	if strings.Contains(out.String(), "Password of the default user") {
		t.Error("asked for the password of an existing user")
	}
}

func TestAskOptionsNewDatabaseNeedsUser(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017}
	o.User.Password = ""
	o.MarkUserCreated()
	fio, out := answers("", "", "", "", "", "", "", "", "27018", "", "", "", "", "", "", "", "", "alice-password", "alice-password", "")
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if o.Mongo.Port != 27018 || o.User.Password != "alice-password" {
		t.Errorf("port = %d, password = %q", o.Mongo.Port, o.User.Password)
	}
}

func TestAskAborts(t *testing.T) {
	o := DefaultOptions()
	fio, _ := answers("example.com")
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); !errors.Is(err, ErrAborted) {
		t.Errorf("end of input: %v, want ErrAborted", err)
	}
}

func TestAskDataDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	fio, out := answers("/", file, filepath.Join(dir, "new", "..", "data"))
	got, err := AskDataDir(context.Background(), fio, "/srv/gostfix")
	if err != nil || got != filepath.Join(dir, "data") {
		t.Errorf("AskDataDir = %q, %v\n%s", got, err, out)
	}

	home, _ := os.UserHomeDir()
	if got, err := NormalizeDataDir("~/mail"); err != nil || got != filepath.Join(home, "mail") {
		t.Errorf("NormalizeDataDir = %q, %v", got, err)
	}
}

func TestConfirm(t *testing.T) {
	for answer, want := range map[string]bool{"y": true, "n": false, "": false} {
		fio, _ := answers(answer)
		if got, err := Confirm(context.Background(), fio, "Continue?", ""); err != nil || got != want {
			t.Errorf("Confirm(%q) = %v, %v", answer, got, err)
		}
	}
}

func TestPromptsCanBeCancelled(t *testing.T) {
	in, writer := io.Pipe() // never answers
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() {
		_, err := AskDataDir(ctx, FormIO{In: in, Out: io.Discard, Accessible: true}, "/srv/x")
		cancelled <- err
	}()
	cancel()
	select {
	case err := <-cancelled:
		if !errors.Is(err, ErrAborted) {
			t.Errorf("err = %v, want ErrAborted", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the prompt ignores the cancellation")
	}
}

func TestPromptsShowLabelsAndDefaults(t *testing.T) {
	fio, out := answers(slices.Repeat([]string{""}, 15)...)
	o := testOptions(t)
	o.MarkUserCreated()
	o.MailboxMode = MailboxMultiple
	o.User.ExtraEmails = []string{"info@example.com"}
	if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"[example.com]:", "[mail.example.com]:", "How do users reach the web interface? [1]", "ports 25 and 587", "HTTPS port of the web interface [443]:",
		"Database server [1]", "How are mailboxes handled? [2]", "How does postfix pass new mail to gostfix? [1]", "May users encrypt their mailboxes? [1]", "TLS certificate for mail and web [3]",
		"[alice@example.com]:", "Full name (optional) [Alice A]:", "[info@example.com]:",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the prompts miss %q:\n%s", want, out)
		}
	}
}
