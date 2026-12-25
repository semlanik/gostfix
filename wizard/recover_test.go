package wizard

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
	o.ForbidEncryption = true
	o.MarkUserCreated()
	got := recoverWithoutState(t, o)
	want := DefaultOptions()
	want.DataDir = o.DataDir
	want.Domain = o.Domain
	want.Hostname = o.Hostname
	want.WebPort = o.WebPort
	want.MailboxMode = o.MailboxMode
	want.ForbidEncryption = true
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

func TestRecoverOptionsHandWritten(t *testing.T) {
	dir := writeHandWritten(t, handWritten)
	got := RecoverOptions(dir)
	want := DefaultOptions()
	want.DataDir, want.Domain, want.Hostname = dir, "example.com", "mail.example.com"
	want.WebAddress, want.WebPort, want.MailAddress, want.NoSubmission = "127.0.0.1", 65200, "192.0.2.1", true
	want.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27017, User: "root", Password: "secret"}
	want.Cert = CertOptions{Mode: CertLetsEncrypt, Name: "mail.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestRecoverOptionsPorts(t *testing.T) {
	for ports, want := range map[string][]hostPort{
		`"25:25", "587:587", "8443:65200"`:                        {{"", 25}, {"", 587}, {"", 8443}},
		`"[2001:db8::1]:25:25", "[::1]:65200:65200/tcp"`:          {{"2001:db8::1", 25}, {"::1", 65200}},
		`"0.0.0.0:25:25", "587:587", "[::]:443:65200"`:            {{"", 25}, {"", 587}, {"", 443}},
		`"25:25", {target: 65200, published: 81, host_ip: "::1"}`: {{"", 25}, {"::1", 81}},
		`"192.0.2.1:25:25", "192.0.2.2:25:25", "443:65200"`:       {{"192.0.2.1", 25}, {"", 443}},
	} {
		dir := writeHandWritten(t, "services: {gostfix: {image: \"gostfix:1\", ports: ["+ports+"]}}\n")
		assertEqual(t, ports, RecoverOptions(dir).hostPorts(), want)
	}
}

func TestRecoverOptionsInternalDatabase(t *testing.T) {
	dir := writeHandWritten(t, handWritten)
	writeTestFile(t, filepath.Join(dir, "config", "gostfix.json"), `{"useExternal": false, "databases": {"gostfix": {
"internal": {"host": "db.example.com", "port": 27018}, "external": {"host": "other.example.com", "port": 1}}}}`)
	if got := RecoverOptions(dir).Mongo; got.Host != "db.example.com" || got.Port != 27018 {
		t.Errorf("mongo = %+v", got)
	}
}

func TestRecoverOptionsMountedCertificate(t *testing.T) {
	letsEncrypt(t)
	for source, want := range map[string]string{"/etc/letsencrypt/live/web": "web", "/etc/letsencrypt/live/web/fullchain.pem": "web", "/etc/letsencrypt/live/..": "", "/other/live/web": ""} {
		compose := "services: {gostfix: {image: \"gostfix:1\", environment: {TLS_CERT: /certs/fullchain.pem}, volumes: [\"" + source + ":/certs/fullchain.pem:ro\"]}}\n"
		dir := writeHandWritten(t, compose)
		if got := RecoverOptions(dir).Cert.Name; got != want {
			t.Errorf("%s: %q, want %q", source, got, want)
		}
		if a, err := FindAdoption(dir); err != nil || a.Override != nil {
			t.Errorf("%s would hide the certificate: %s, %v", source, a.Override, err)
		}
	}
}

func TestRecoverOptionsTestCertificate(t *testing.T) {
	letsEncrypt(t)
	issue(t, "test", "mail.example.com", testIssuer, testNow)
	dir := writeHandWritten(t, strings.ReplaceAll(handWritten, "/etc/letsencrypt/live/mail.example.com/", "/etc/letsencrypt/live/test/"))
	if got := RecoverOptions(dir).Cert; got.Name != "test" || !got.Staging {
		t.Errorf("cert = %+v", got)
	}
}

// Older versions of the wizard had certbot in a container, its certificates are
// unknown to the certbot of the machine.
func TestRecoverOptionsCertbotContainer(t *testing.T) {
	for _, staging := range []string{"", "-staging"} {
		dir := writeHandWritten(t, `name: gostfix
services:
  gostfix:
    image: gostfix:local
    environment: {TLS_CERT: /etc/letsencrypt/live/mail.example.com`+staging+`/fullchain.pem}
    volumes: [{type: bind, source: ./letsencrypt, target: /etc/letsencrypt, read_only: true}]
  certbot: {image: certbot/certbot}
`)
		if got := RecoverOptions(dir).Cert; got != (CertOptions{Mode: CertLetsEncrypt, Staging: staging != ""}) {
			t.Errorf("cert = %+v", got)
		}
	}
}
