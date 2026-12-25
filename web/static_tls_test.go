package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"gostfix/config"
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
	if err := loader.load(); err == nil {
		t.Fatal("a missing certificate should be an error")
	}
	if _, err := loader.getCertificate(nil); err == nil {
		t.Fatal("there is no certificate")
	}

	expect := func(what string, want int64) {
		t.Helper()
		loader.reload()
		cert, err := loader.getCertificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := leaf.SerialNumber.Int64(); got != want {
			t.Fatalf("%s: serial = %d, want %d", what, got, want)
		}
	}

	now := time.Now()
	writeTestCert(t, loader.certFile, loader.keyFile, 1, now)
	expect("first", 1)
	writeTestCert(t, loader.certFile, loader.keyFile, 2, now.Add(time.Minute))
	expect("renewal", 2)
	key, err := os.ReadFile(loader.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loader.keyFile, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("a broken renewal keeps the old one", 2)
	// The certificate has the same time as before, only the key changed.
	if err := errors.Join(os.WriteFile(loader.keyFile, key, 0600), os.Chtimes(loader.keyFile, now, now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := loader.load(); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(loader.keyFile); !loader.modTimes[1].Equal(info.ModTime()) {
		t.Error("a new key alone isn't loaded")
	}
}

// Handshakes read while the watcher loads.
func TestServerWithTLS(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.GostfixConfig{WebPort: "0", WebTLSCert: filepath.Join(dir, "cert.pem"), WebTLSKey: filepath.Join(dir, "key.pem")}
	srv, err := NewServerWithDeps(ServerDeps{Config: cfg, Storage: newFakeWebStorage(), Authenticator: newFakeWebAuth(), TemplatesDir: "templates", StaticDir: "."})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Run(); srv.Error() == "" {
		t.Error("runs without a certificate")
	}
	if srv.httpServer.TLSConfig == nil || srv.httpServer.TLSConfig.MinVersion != tls.VersionTLS12 {
		t.Error("TLS isn't configured before the start")
	}
}
