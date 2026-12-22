package wizard

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func recoverWithoutState(t *testing.T, o Options) Options {
	t.Helper()
	install(t, o)
	if err := os.Remove(filepath.Join(o.DataDir, stateFile)); err != nil {
		t.Fatal(err)
	}
	return RecoverOptions(o.DataDir)
}

func TestRecoverOptionsEmpty(t *testing.T) {
	dir := t.TempDir()
	want := DefaultOptions()
	want.DataDir = dir
	if got := RecoverOptions(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestRecoverOptionsBroken(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"config/main.cf", "config/main.ini", "config/gostfix.json", composeFile, certFile, keyFile} {
		writeTestFile(t, filepath.Join(dir, path), "{[")
	}
	RecoverOptions(dir)
}

func TestRecoverOptionsContainer(t *testing.T) {
	o := testOptions(t)
	o.WebPort = 8443
	o.MailboxMode = MailboxMultiple
	o.MarkUserCreated()
	got := recoverWithoutState(t, o)
	want := DefaultOptions()
	want.DataDir = o.DataDir
	want.Domain = o.Domain
	want.Hostname = o.Hostname
	want.WebPort = o.WebPort
	want.MailboxMode = o.MailboxMode
	want.Cert = CertOptions{Mode: CertFiles,
		CertFile: filepath.Join(o.DataDir, certFile), KeyFile: filepath.Join(o.DataDir, keyFile)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestRecoverOptionsCertificateFiles(t *testing.T) {
	o := testOptions(t)
	cert, key := writeTestPair(t, o.Hostname, o.Domain, testNow)
	o.Cert = CertOptions{Mode: CertFiles, CertFile: cert, KeyFile: key}
	got := recoverWithoutState(t, o)
	want := CertOptions{Mode: CertFiles,
		CertFile: filepath.Join(o.DataDir, certFile), KeyFile: filepath.Join(o.DataDir, keyFile)}
	if got.Cert != want {
		t.Errorf("cert = %+v, want %+v", got.Cert, want)
	}
}

func TestRecoverOptionsPartial(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "config", "main.cf"), "mydomain = example.org\nmyhostname = mx.example.org\n")
	got := RecoverOptions(dir)
	if got.DataDir != dir || got.Domain != "example.org" || got.Hostname != "mx.example.org" {
		t.Errorf("options = %+v", got)
	}
	if got.WebPort != 443 || got.Mongo.Mode != MongoContainer || got.MailboxMode != MailboxSingle {
		t.Errorf("defaults were not kept: %+v", got)
	}
}

func TestRecoverOptionsExternal(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27018, User: "root", Password: "p@ss"}
	got := recoverWithoutState(t, o)
	if got.Mongo != o.Mongo {
		t.Errorf("mongo = %+v, want %+v", got.Mongo, o.Mongo)
	}
	if got.Domain != o.Domain || got.Hostname != o.Hostname || got.WebPort != o.WebPort || got.MailboxMode != o.MailboxMode {
		t.Errorf("options = %+v", got)
	}
}

func TestRecoverOptionsIgnoresState(t *testing.T) {
	o := testOptions(t)
	o.MarkUserCreated()
	got := recoverWithoutState(t, o)
	if got.CreatedUser != "" || got.CreatedIn != "" || got.SourceDir != "" || !reflect.DeepEqual(got.User, UserOptions{}) {
		t.Errorf("state or user answers were recovered: %+v", got)
	}
}

func TestRecoverOptionsLetsEncrypt(t *testing.T) {
	for _, staging := range []bool{false, true} {
		o := testOptions(t)
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "a@example.org", AgreeTOS: true, Staging: staging}
		got := recoverWithoutState(t, o)
		if got.Cert.Mode != CertLetsEncrypt || got.Cert.Staging != staging {
			t.Errorf("staging %v: cert = %+v", staging, got.Cert)
		}
	}
}
