package wizard

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// askAgain answers with the defaults after the given answers.
func askAgain(t *testing.T, r Runner, o *Options, lines ...string) string {
	t.Helper()
	fio, out := answers(append(lines, slices.Repeat([]string{""}, 25)...)...)
	if err := AskOptions(context.Background(), fio, r, o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out.String()
}

func existingOptions(t *testing.T) Options {
	o := testOptions(t)
	o.MarkUserCreated()
	o.Installed = &oldBuild
	return o
}

func TestAskWebAccess(t *testing.T) {
	o := existingOptions(t)
	out := askAgain(t, &recordingRunner{}, &o, "", "", "2", "0.0.0.0", "", "587", "", "localhost", "192.0.2.1", "n")
	if o.WebAddress != "127.0.0.1" || o.WebPort != 65200 || o.MailAddress != "192.0.2.1" || !o.NoSubmission {
		t.Errorf("%+v\n%s", o, out)
	}
	for _, want := range []string{"https://127.0.0.1:65200", "192.0.2.1", "mail programs can't send"} {
		if !strings.Contains(o.Summary(), want) {
			t.Errorf("the summary misses %q:\n%s", want, o.Summary())
		}
	}
	want := o
	askAgain(t, &recordingRunner{}, &o) // everything stays
	if o.WebAddress != want.WebAddress || o.WebPort != want.WebPort || o.MailAddress != want.MailAddress || o.NoSubmission != want.NoSubmission {
		t.Errorf("got  %+v\nwant %+v", o, want)
	}
	askAgain(t, &recordingRunner{}, &o, "", "", "1", "", "all", "y")
	if o.WebAddress != "" || o.WebPort != 443 || o.MailAddress != "" || o.NoSubmission {
		t.Errorf("direct access again: %+v", o)
	}
}

func TestAskWebAccessDefault(t *testing.T) {
	old := PortAnswers
	defer func() { PortAnswers = old }()
	PortAnswers = func(port int) bool { return port == 443 }
	for name, tt := range map[string]struct {
		change func(*Options)
		want   string
	}{
		"new":      {func(o *Options) { o.Installed = nil }, "127.0.0.1"},
		"existing": {func(*Options) {}, ""},
		"clean":    {func(o *Options) { o.Installed, o.Fresh = nil, true }, ""},
	} {
		o := existingOptions(t)
		tt.change(&o)
		if askAgain(t, &recordingRunner{}, &o); o.WebAddress != tt.want {
			t.Errorf("%s: %q, want %q", name, o.WebAddress, tt.want)
		}
	}
}

// Domain, host, access, port, mail address, 587, database, its password, mailboxes, delivery, encryption, user, name.
var untilCertificate = slices.Repeat([]string{""}, 13)

func TestAskCertbotHasCertificate(t *testing.T) {
	letsEncrypt(t)
	issue(t, "other-name", "mail.example.com", realIssuer, testClock())
	o := existingOptions(t)
	out := askAgain(t, &recordingRunner{}, &o, append(untilCertificate, "1")...)
	if o.Cert.Mode != CertLetsEncrypt || o.Cert.Name != "other-name" || o.Cert.Webroot != "" || strings.Contains(out, "Contact e-mail") {
		t.Errorf("%+v\n%s", o.Cert, out)
	}
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
	// The certificate isn't for this host name.
	o.Hostname = "mx.example.com"
	out = askAgain(t, &recordingRunner{}, &o, append(untilCertificate, "", "", "admin@example.org", "y")...)
	if o.Cert.Name != "" || o.Cert.Email != "admin@example.org" {
		t.Errorf("%+v\n%s", o.Cert, out)
	}
	// Another mode doesn't keep the answers for certbot.
	if askAgain(t, &recordingRunner{}, &o, append(untilCertificate, "3")...); o.Cert.Name+o.Cert.Webroot != "" {
		t.Errorf("%+v", o.Cert)
	}
}

func TestAskCertbotWebroot(t *testing.T) {
	letsEncrypt(t)
	dir := t.TempDir()
	o := existingOptions(t)
	out := askAgain(t, &recordingRunner{}, &o, append(untilCertificate, "1", "y", "admin@example.org", "y", "2", "html", dir)...)
	if o.Cert.Webroot != dir || !o.Cert.Staging || o.Cert.Name != "" {
		t.Errorf("%+v\n%s", o.Cert, out)
	}
}

func TestAskCertbotMissing(t *testing.T) {
	letsEncrypt(t)
	r := &recordingRunner{}
	r.run = func(line string, _ io.Reader, _ io.Writer) error { return errors.New("not found") }
	o := existingOptions(t)
	out := askAgain(t, r, &o, append(untilCertificate, "1", "3")...)
	if o.Cert.Mode != CertSelfSigned || !strings.Contains(out, ErrNoCertbot.Error()) {
		t.Errorf("%+v\n%s", o.Cert, out)
	}
	IsRoot = func() bool { return false }
	out = askAgain(t, &recordingRunner{}, &o, append(untilCertificate, "1", "3")...)
	if o.Cert.Mode != CertSelfSigned || !strings.Contains(out, ErrNotRoot.Error()) {
		t.Errorf("%+v\n%s", o.Cert, out)
	}
}

func TestAskMissingCertbot(t *testing.T) {
	letsEncrypt(t)
	o := existingOptions(t)
	o.Cert = CertOptions{Mode: CertLetsEncrypt}
	fio, out := answers("admin@example.org", "y", "1")
	if err := AskMissing(context.Background(), fio, &recordingRunner{}, &o, Missing{Certbot: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := o.Validate(); err != nil || o.Cert.Email != "admin@example.org" {
		t.Errorf("%+v, %v", o.Cert, err)
	}
}

func TestAskTakeOverUsers(t *testing.T) {
	for answer, asks := range map[string]bool{"": false, "n": true} {
		o := testOptions(t)
		o.MarkUserCreated() // by an interrupted run
		o.TakeOver, o.User.Password = true, ""
		out := askAgain(t, &recordingRunner{}, &o, append(slices.Clone(untilCertificate[:11]), answer)...)
		if o.needsUser() != asks || strings.Contains(out, "Password of the default user") != asks {
			t.Errorf("answer %q: needsUser = %v\n%s", answer, o.needsUser(), out)
		}
	}
}
