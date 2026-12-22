package wizard

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func parseTestCertificate(t *testing.T, certPEM, keyPEM []byte) *x509.Certificate {
	t.Helper()
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return cert
}

func writeTestPair(t *testing.T, host, domain string, now time.Time) (string, string) {
	t.Helper()
	certPEM, keyPEM, err := GenerateSelfSigned(host, domain, now)
	if err != nil {
		t.Fatalf("GenerateSelfSigned: %v", err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestGenerateSelfSigned(t *testing.T) {
	const host, domain = "mail.example.com", "example.com"
	now := testNow
	certPEM, keyPEM, err := GenerateSelfSigned(host, domain, now)
	if err != nil {
		t.Fatal(err)
	}
	cert := parseTestCertificate(t, certPEM, keyPEM)
	if block, _ := pem.Decode(certPEM); block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("certificate is not a CERTIFICATE PEM block")
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil || keyBlock.Type != "PRIVATE KEY" {
		t.Fatal("key is not a PRIVATE KEY PEM block")
	}
	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		t.Fatalf("ParsePKCS8PrivateKey: %v", err)
	}
	privateKey, ok := key.(*ecdsa.PrivateKey)
	if !ok || privateKey.Curve != elliptic.P256() {
		t.Fatal("private key is not ECDSA P-256")
	}
	if cert.Subject.CommonName != host {
		t.Fatalf("CommonName = %q, want %q", cert.Subject.CommonName, host)
	}
	if len(cert.DNSNames) != 2 {
		t.Fatalf("DNSNames = %v", cert.DNSNames)
	}
	names := map[string]bool{}
	for _, name := range cert.DNSNames {
		names[name] = true
	}
	if !names[host] || !names[domain] {
		t.Fatalf("DNSNames = %v", cert.DNSNames)
	}
	for _, name := range []string{host, domain} {
		if err := cert.VerifyHostname(name); err != nil {
			t.Errorf("VerifyHostname(%q): %v", name, err)
		}
	}
	if err := cert.VerifyHostname("wrong.example.com"); err == nil {
		t.Fatal("VerifyHostname accepted a wrong host")
	}
	if !cert.NotBefore.Equal(now.Add(-time.Hour)) || !cert.NotAfter.Equal(now.Add(825*24*time.Hour)) {
		t.Fatalf("validity = %v to %v", cert.NotBefore, cert.NotAfter)
	}
	for _, at := range []time.Time{now, now.Add(824 * 24 * time.Hour)} {
		if at.Before(cert.NotBefore) || at.After(cert.NotAfter) {
			t.Fatalf("certificate is not valid at %v", at)
		}
	}
	if cert.KeyUsage != x509.KeyUsageDigitalSignature || len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatalf("key usages = %v, %v", cert.KeyUsage, cert.ExtKeyUsage)
	}
	if !cert.BasicConstraintsValid {
		t.Fatal("BasicConstraintsValid is false")
	}
	if cert.SerialNumber == nil || cert.SerialNumber.Sign() <= 0 || cert.SerialNumber.BitLen() > 128 {
		t.Fatalf("serial number = %v", cert.SerialNumber)
	}
	otherCertPEM, otherKeyPEM, err := GenerateSelfSigned(host, domain, now)
	if err != nil {
		t.Fatal(err)
	}
	other := parseTestCertificate(t, otherCertPEM, otherKeyPEM)
	if cert.SerialNumber.Cmp(other.SerialNumber) == 0 {
		t.Fatal("serial numbers are not random")
	}
	t.Run("same host and domain", func(t *testing.T) {
		certPEM, keyPEM, err := GenerateSelfSigned(host, host, now)
		if err != nil {
			t.Fatal(err)
		}
		cert := parseTestCertificate(t, certPEM, keyPEM)
		if len(cert.DNSNames) != 1 || cert.DNSNames[0] != host {
			t.Fatalf("DNSNames = %v", cert.DNSNames)
		}
	})
}

func TestLoadKeyPair(t *testing.T) {
	const host, domain = "mail.example.com", "example.com"
	now := testNow
	certFile, keyFile := writeTestPair(t, host, domain, now)
	wantCert, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	wantKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := LoadKeyPair(certFile, keyFile, host, now)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(certPEM, wantCert) || !bytes.Equal(keyPEM, wantKey) {
		t.Fatal("LoadKeyPair did not return the file bytes unchanged")
	}
	parseTestCertificate(t, certPEM, keyPEM)

	t.Run("missing file", func(t *testing.T) {
		if _, _, err := LoadKeyPair(filepath.Join(t.TempDir(), "missing.pem"), keyFile, host, now); err == nil {
			t.Fatal("expected an error for a missing file")
		}
	})
	t.Run("key of another pair", func(t *testing.T) {
		_, otherKeyFile := writeTestPair(t, host, domain, now)
		if _, _, err := LoadKeyPair(certFile, otherKeyFile, host, now); err == nil {
			t.Fatal("expected an error for a mismatched key")
		}
	})
	t.Run("wrong host", func(t *testing.T) {
		if _, _, err := LoadKeyPair(certFile, keyFile, "wrong.example.com", now); err == nil {
			t.Fatal("expected an error for a wrong host")
		}
	})
	t.Run("expired", func(t *testing.T) {
		if _, _, err := LoadKeyPair(certFile, keyFile, host, now.Add(900*24*time.Hour)); err == nil {
			t.Fatal("expected an error for an expired certificate")
		}
	})
	t.Run("not yet valid", func(t *testing.T) {
		if _, _, err := LoadKeyPair(certFile, keyFile, host, now.Add(-2*24*time.Hour)); err == nil {
			t.Fatal("expected an error for a certificate that is not yet valid")
		}
	})
}
