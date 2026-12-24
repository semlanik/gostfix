package wizard

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// letsEncrypt gives the test a directory of certbot of its own.
func letsEncrypt(t *testing.T) string {
	t.Helper()
	oldDir, oldRoot := LetsEncryptDir, IsRoot
	LetsEncryptDir, IsRoot = t.TempDir(), func() bool { return true }
	t.Cleanup(func() { LetsEncryptDir, IsRoot = oldDir, oldRoot })
	return LetsEncryptDir
}

// issue puts a certificate into the directory like certbot does.
func issue(t *testing.T, name, host, issuer string, now time.Time) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{Organization: []string{issuer}}}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(90 * 24 * time.Hour),
	}, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	archive, live := filepath.Join(LetsEncryptDir, "archive", name), filepath.Join(LetsEncryptDir, "live", name)
	renewal := filepath.Join(LetsEncryptDir, "renewal")
	for _, dir := range []string{archive, live, renewal} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(file, kind string, der []byte) {
		path := filepath.Join(archive, file+"1.pem")
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(live, file+".pem")
		_ = os.Remove(link)
		if err := os.Symlink("../../archive/"+name+"/"+file+"1.pem", link); err != nil {
			t.Fatal(err)
		}
	}
	write("fullchain", "CERTIFICATE", der)
	write("privkey", "PRIVATE KEY", keyDER)
	if err := os.WriteFile(filepath.Join(renewal, name+".conf"), []byte("[renewalparams]\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

const (
	realIssuer = "Let's Encrypt"
	testIssuer = "(STAGING) Let's Encrypt"
)

func letsEncryptOptions(t *testing.T) Options {
	o := testOptions(t)
	o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.org", AgreeTOS: true}
	return o
}

func TestCheckCertbot(t *testing.T) {
	letsEncrypt(t)
	r := &recordingRunner{}
	if err := CheckCertbot(context.Background(), r); err != nil || strings.Join(r.lines, ";") != "certbot --version" {
		t.Errorf("CheckCertbot = %v, commands %q", err, r.lines)
	}
	missing := &recordingRunner{run: func(string, io.Reader, io.Writer) error { return errCommand }}
	if err := CheckCertbot(context.Background(), missing); !errors.Is(err, ErrNoCertbot) {
		t.Errorf("without certbot: %v", err)
	}
	IsRoot = func() bool { return false }
	if err := CheckCertbot(context.Background(), r); !errors.Is(err, ErrNotRoot) {
		t.Errorf("without root: %v", err)
	}
}

func TestFindCertificate(t *testing.T) {
	type cert struct {
		name, host, issuer string
		age                time.Duration
	}
	const day = 24 * time.Hour
	host := "mail.example.com"
	for name, tt := range map[string]struct {
		certs   []cert
		stored  string
		staging bool
		want    string
	}{
		"none":                     {want: ""},
		"host name":                {certs: []cert{{"a.example.com", host, realIssuer, 0}, {host, host, realIssuer, 0}}, want: host},
		"stored one first":         {certs: []cert{{"a.example.com", host, realIssuer, 0}, {host, host, realIssuer, 0}}, stored: "a.example.com", want: "a.example.com"},
		"stored one is gone":       {certs: []cert{{host, host, realIssuer, 0}}, stored: "a.example.com", want: host},
		"another name":             {certs: []cert{{"b.example.com", host, realIssuer, 0}, {"a.example.com", "a.example.com", realIssuer, 0}}, want: "b.example.com"},
		"expired":                  {certs: []cert{{host, host, realIssuer, 91 * day}}, want: ""},
		"staging isn't a real one": {certs: []cert{{host, host, testIssuer, 0}}, want: ""},
		"real isn't staging":       {certs: []cert{{host, host, realIssuer, 0}}, staging: true, want: ""},
		"staging":                  {certs: []cert{{host, host, realIssuer, 0}, {host + "-staging", host, testIssuer, 0}}, staging: true, want: host + "-staging"},
	} {
		t.Run(name, func(t *testing.T) {
			letsEncrypt(t)
			for _, c := range tt.certs {
				issue(t, c.name, c.host, c.issuer, testNow.Add(-c.age))
			}
			o := letsEncryptOptions(t)
			o.Cert.Name, o.Cert.Staging = tt.stored, tt.staging
			if got, err := FindCertificate(o, testNow); got != tt.want || err != nil {
				t.Errorf("FindCertificate = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestFindCertificateWithoutRenewal(t *testing.T) {
	dir := letsEncrypt(t)
	issue(t, "mail.example.com", "mail.example.com", realIssuer, testNow)
	if err := os.Remove(filepath.Join(dir, "renewal", "mail.example.com.conf")); err != nil {
		t.Fatal(err)
	}
	if got, err := FindCertificate(letsEncryptOptions(t), testNow); got != "" || err != nil {
		t.Errorf("certbot doesn't renew it, but it was found: %q, %v", got, err)
	}
}

func TestFindCertificateWithoutPermission(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	dir := letsEncrypt(t)
	issue(t, "mail.example.com", "mail.example.com", realIssuer, testNow)
	live := filepath.Join(dir, "live")
	if err := os.Chmod(live, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(live, 0700)
	if got, err := FindCertificate(letsEncryptOptions(t), testNow); got != "" || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("FindCertificate = %q, %v", got, err)
	}
}

func TestObtainCertificateRequests(t *testing.T) {
	const common = "certbot certonly --non-interactive --agree-tos --keep-until-expiring -m admin@example.org --cert-name "
	for name, tt := range map[string]struct {
		change     func(*Options)
		cert, args string
	}{
		"port 80": {func(*Options) {}, "mail.example.com", " -d mail.example.com --standalone"},
		"webroot": {func(o *Options) { o.Cert.Webroot = "/var/www/html" }, "mail.example.com", " -d mail.example.com --webroot -w /var/www/html"},
		"staging": {func(o *Options) { o.Cert.Staging, o.Cert.Name = true, "mail.example.com" }, "mail.example.com-staging", " -d mail.example.com --standalone --staging"},
	} {
		t.Run(name, func(t *testing.T) {
			letsEncrypt(t)
			o := letsEncryptOptions(t)
			tt.change(&o)
			issuer := realIssuer
			if o.Cert.Staging {
				issuer = testIssuer
			}
			r := &recordingRunner{run: func(string, io.Reader, io.Writer) error {
				issue(t, tt.cert, "mail.example.com", issuer, testNow)
				return nil
			}}
			files, err := ObtainCertificate(context.Background(), r, &o, testNow, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if want := common + tt.cert + tt.args; strings.Join(r.lines, ";") != want {
				t.Errorf("commands = %q\nwant %q", r.lines, want)
			}
			if o.Cert.Name != tt.cert {
				t.Errorf("name = %q", o.Cert.Name)
			}
			want, _ := os.ReadFile(filepath.Join(LetsEncryptDir, "live", tt.cert, "privkey.pem"))
			if len(files) != 2 || files[0].Path != certFile || files[0].Mode != 0644 || files[1].Path != keyFile || files[1].Mode != 0600 || !bytes.Equal(files[1].Data, want) {
				t.Errorf("files = %+v", files)
			}
		})
	}
}

func TestObtainCertificateReuses(t *testing.T) {
	letsEncrypt(t)
	issue(t, "mail.example.com", "mail.example.com", realIssuer, testNow)
	o, r := letsEncryptOptions(t), &recordingRunner{}
	o.Cert.Email, o.Cert.AgreeTOS = "", false
	files, err := ObtainCertificate(context.Background(), r, &o, testNow, io.Discard)
	if err != nil || len(files) != 2 || len(r.lines) != 0 || o.Cert.Name != "mail.example.com" {
		t.Errorf("files %d, commands %q, name %q, %v", len(files), r.lines, o.Cert.Name, err)
	}
}

func TestObtainCertificateFails(t *testing.T) {
	for name, run := range map[string]func(t *testing.T) error{
		"certbot fails":  func(*testing.T) error { return errCommand },
		"no certificate": func(*testing.T) error { return nil },
		"of another host name": func(t *testing.T) error {
			issue(t, "mail.example.com", "www.example.com", realIssuer, testNow)
			return nil
		},
		"of the test server": func(t *testing.T) error {
			issue(t, "mail.example.com", "mail.example.com", testIssuer, testNow)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			letsEncrypt(t)
			o := letsEncryptOptions(t)
			r := &recordingRunner{run: func(string, io.Reader, io.Writer) error { return run(t) }}
			if files, err := ObtainCertificate(context.Background(), r, &o, testNow, io.Discard); err == nil || files != nil || o.Cert.Name != "" {
				t.Errorf("files %v, name %q, %v", files, o.Cert.Name, err)
			}
		})
	}
}

func TestRenewalNote(t *testing.T) {
	old := certbotCron
	defer func() { certbotCron = old }()
	certbotCron = filepath.Join(t.TempDir(), "certbot")
	timers := "Thu 2026-12-24 certbot.timer certbot.service\n"
	r := &recordingRunner{run: func(_ string, _ io.Reader, out io.Writer) error { _, err := io.WriteString(out, timers); return err }}
	if note := RenewalNote(context.Background(), r); note != "" {
		t.Errorf("with a timer: %q", note)
	}
	timers = "logrotate.timer\n"
	if note := RenewalNote(context.Background(), r); !strings.Contains(note, "certbot renew") {
		t.Errorf("without a timer: %q", note)
	}
	if err := os.WriteFile(certbotCron, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if note := RenewalNote(context.Background(), r); note != "" {
		t.Errorf("with cron: %q", note)
	}
}
