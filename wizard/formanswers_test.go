package wizard

import (
	"context"
	"errors"
	"io"
	"path/filepath"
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
		o.TakeOver, o.User.Password = true, ""
		out := askAgain(t, &recordingRunner{}, &o, append(slices.Clone(untilCertificate[:11]), answer)...)
		if o.needsUser() != asks || strings.Contains(out, "Password of the default user") != asks {
			t.Errorf("answer %q: needsUser = %v\n%s", answer, o.needsUser(), out)
		}
	}
}

// Creating the user of an old database again would replace a password.
func TestMayHaveUsers(t *testing.T) {
	external := func(host string) MongoOptions { return MongoOptions{Mode: MongoExternal, Host: host, Port: 27017} }
	container := MongoOptions{Mode: MongoContainer}
	for name, tt := range map[string]struct {
		known, now MongoOptions // known: where a user was created, no mode: nowhere
		database   bool         // there is one in the data directory
		fresh      bool
		want       bool
	}{
		"new directory":                     {now: container, fresh: true},
		"left files, new installation":      {now: container, fresh: true, database: true},
		"no database yet":                   {now: container},
		"state lost":                        {now: container, database: true, want: true},
		"known":                             {known: container, now: container, database: true},
		"new external":                      {now: external("db"), fresh: true, want: true},
		"known external":                    {known: external("db"), now: external("DB")},
		"another external":                  {known: external("db"), now: external("db2"), want: true},
		"back to the container of before":   {known: external("db"), now: container, database: true, want: true},
		"first time with a container":       {known: external("db"), now: container},
		"the same under another name":       {known: external("localhost"), now: external("127.0.0.1")},
		"the same under another name, IPv6": {known: external("::1"), now: external("localhost")},
	} {
		t.Run(name, func(t *testing.T) {
			o := testOptions(t)
			o.Fresh = tt.fresh
			if tt.known.Mode != "" {
				o.Mongo = tt.known
				o.MarkUserCreated()
			}
			o.Mongo = tt.now
			if tt.database {
				writeTestFile(t, filepath.Join(o.DataDir, "db", "WiredTiger"), "users")
			}
			if got := o.mayHaveUsers(); got != tt.want {
				t.Errorf("mayHaveUsers = %v", got)
			}
			if !tt.want && tt.known.Mode != "" && tt.known.Mode == tt.now.Mode && o.needsUser() {
				t.Error("the known user would be created again")
			}
		})
	}
}

func TestAskUsersOfExistingDatabase(t *testing.T) {
	toMongo := untilCertificate[:6]
	for name, tt := range map[string]struct {
		answers []string
		asks    bool // for a password
	}{
		"container, default yes": {[]string{"", "mongo-password", "", "", "", ""}, false},
		"container, no":          {[]string{"", "mongo-password", "", "", "", "n"}, true},
		"external, default no":   {[]string{"2", "db", "", "", "", "", "", "", ""}, true},
		"external, yes":          {[]string{"2", "db", "", "", "", "", "", "", "y"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			o := testOptions(t)
			o.User.Password = ""
			writeTestFile(t, filepath.Join(o.DataDir, "db", "WiredTiger"), "users")
			fio, out := answers(append(append(slices.Clone(toMongo), tt.answers...), slices.Repeat([]string{""}, 25)...)...)
			if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !strings.Contains(out.String(), "Does the database have its users already?") {
				t.Errorf("not asked\n%s", out)
			}
			if o.needsUser() != tt.asks || strings.Contains(out.String(), "Password of the default user") != tt.asks {
				t.Errorf("needsUser = %v\n%s", o.needsUser(), out)
			}
		})
	}
}

// The password of one server must not be sent to another one.
func TestStoredMongoPasswordIsForOneServer(t *testing.T) {
	toMongo := untilCertificate[:6]
	for name, tt := range map[string]struct {
		mode    string
		answers []string // address, port, user, password
		want    string
	}{
		"unchanged":      {"", []string{"", "", "", ""}, "stored"},
		"another host":   {"", []string{"db2", "", "", ""}, ""},
		"another port":   {"", []string{"", "27018", "", ""}, ""},
		"another user":   {"", []string{"", "", "other", ""}, ""},
		"a new password": {"", []string{"", "", "", "new"}, "new"},
	} {
		t.Run(name, func(t *testing.T) {
			o := testOptions(t)
			o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db", Port: 27017, User: "gostfix", Password: "stored"}
			o.User.Password = ""
			o.MarkUserCreated()
			fio, out := answers(append(append(append(slices.Clone(toMongo), tt.mode), tt.answers...), slices.Repeat([]string{""}, 25)...)...)
			if err := AskOptions(context.Background(), fio, &recordingRunner{}, &o); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if o.Mongo.Password != tt.want {
				t.Errorf("%+v", o.Mongo)
			}
		})
	}
	t.Run("container", func(t *testing.T) {
		o := testOptions(t)
		o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db", Port: 27017, User: "gostfix", Password: "stored"}
		o.User.Password = ""
		askAgain(t, &recordingRunner{}, &o, append(slices.Clone(toMongo), "1")...)
		if o.Mongo.Mode != MongoContainer || o.Mongo.Password != "" {
			t.Errorf("%+v", o.Mongo)
		}
	})
}
