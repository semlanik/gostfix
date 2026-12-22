package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStaticFilesStayInPublicDirs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.ini"), []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "css"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "css", "a.css"), []byte("css"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &Server{fileServer: http.FileServer(http.Dir(dir))}
	for path, want := range map[string]int{
		"/css/a.css":            http.StatusOK,
		"/css/../main.ini":      http.StatusNotFound,
		"/js/../main.ini":       http.StatusNotFound,
		"/css/x/../../main.ini": http.StatusNotFound,
		"/assets//../main.ini":  http.StatusNotFound,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.URL = &url.URL{Path: path}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("GET %s = %d %q, want %d", path, w.Code, w.Body.String(), want)
		}
	}
}

func writeTestCert(t *testing.T, certFile, keyFile string, serial int64, modTime time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "mail.example.com"},
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for file, block := range map[string]*pem.Block{
		certFile: {Type: "CERTIFICATE", Bytes: der},
		keyFile:  {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCertLoaderPicksUpRenewal(t *testing.T) {
	dir := t.TempDir()
	loader := &certLoader{certFile: filepath.Join(dir, "cert.pem"), keyFile: filepath.Join(dir, "key.pem")}
	if _, err := loader.getCertificate(nil); err == nil {
		t.Fatal("a missing certificate should be an error")
	}

	serial := func() int64 {
		t.Helper()
		cert, err := loader.getCertificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return leaf.SerialNumber.Int64()
	}

	now := time.Now()
	writeTestCert(t, loader.certFile, loader.keyFile, 1, now)
	if got := serial(); got != 1 {
		t.Fatalf("serial = %d, want 1", got)
	}
	writeTestCert(t, loader.certFile, loader.keyFile, 2, now.Add(time.Minute))
	if got := serial(); got != 2 {
		t.Fatalf("serial after renewal = %d, want 2", got)
	}
	if err := os.WriteFile(loader.certFile, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := serial(); got != 2 {
		t.Fatalf("a broken renewal should keep the old certificate, got %d", got)
	}
}
