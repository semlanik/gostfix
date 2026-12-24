package wizard

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// LetsEncryptDir is the directory of certbot, tests replace it.
var LetsEncryptDir = "/etc/letsencrypt"

var (
	ErrNoCertbot = errors.New("certbot is not installed on this machine, Let's Encrypt needs it. Install it, for example with \"apt install certbot\"")
	ErrNotRoot   = errors.New("certbot needs root, start gostfixwizard as root, for example with sudo")
)

// Tests replace them.
var (
	// IsRoot tells whether the wizard may use the directory of certbot.
	IsRoot      = func() bool { return os.Geteuid() == 0 }
	certbotCron = "/etc/cron.d/certbot"
)

// CheckCertbot tells whether certificates of Let's Encrypt can be used here.
func CheckCertbot(ctx context.Context, r Runner) error {
	if err := r.Run(ctx, nil, io.Discard, "certbot", "--version"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrNoCertbot
	}
	if !IsRoot() {
		return ErrNotRoot
	}
	return nil
}

// FindCertificate returns the name of a certificate for the host that certbot
// has and renews, "" if there is none.
func FindCertificate(o Options, now time.Time) (string, error) {
	entries, err := os.ReadDir(filepath.Join(LetsEncryptDir, "live"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	names := []string{o.Cert.Name, o.certName()}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	for _, name := range names {
		if name == "" || !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
			continue
		}
		if _, err := os.Stat(filepath.Join(LetsEncryptDir, "renewal", name+".conf")); errors.Is(err, fs.ErrPermission) {
			return "", err
		} else if err != nil {
			continue // certbot doesn't renew it
		}
		o.Cert.Name = name
		if _, err := CertificateFiles(o, now); err == nil {
			return name, nil
		} else if errors.Is(err, fs.ErrPermission) {
			return "", err
		}
	}
	return "", nil
}

// CertificateFiles returns the certificate that certbot has now as files of the
// data directory.
func CertificateFiles(o Options, now time.Time) ([]File, error) {
	live := filepath.Join(LetsEncryptDir, "live", o.Cert.Name)
	cert, key, err := LoadKeyPair(filepath.Join(live, "fullchain.pem"), filepath.Join(live, "privkey.pem"), o.Hostname, now)
	if err != nil {
		return nil, err
	}
	if isStaging(cert) != o.Cert.Staging {
		return nil, fmt.Errorf("the certificate %s has the wrong issuer: test certificates and trusted ones can't replace each other", o.Cert.Name)
	}
	return certificateFiles(cert, key), nil
}

func certificateFiles(cert, key []byte) []File {
	return []File{{Path: certFile, Data: cert, Mode: 0644}, {Path: keyFile, Data: key, Mode: 0600}}
}

// WithCertificate puts the certificate into the files to write, and the present
// answers into the state file if it is one of them.
func WithCertificate(files, certificate []File, o Options) ([]File, error) {
	var all []File
	for _, f := range files {
		if f.Path == certFile || f.Path == keyFile {
			continue
		}
		if f.Path == stateFile {
			all = append(all, certificate...) // the state is always the last one
			certificate = nil
			state, err := stateOf(o)
			if err != nil {
				return nil, err
			}
			f = state
		}
		all = append(all, f)
	}
	return append(all, certificate...), nil
}

// isStaging recognizes the test certificates of Let's Encrypt, no browser trusts them.
func isStaging(certPEM []byte) bool {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	return err == nil && strings.Contains(cert.Issuer.String(), "STAGING")
}

// ObtainCertificate takes the certificate that certbot has, or requests one. It
// sets the name in o and returns the files, without writing them.
func ObtainCertificate(ctx context.Context, r Runner, o *Options, now time.Time, out io.Writer) ([]File, error) {
	name, err := FindCertificate(*o, now)
	if err != nil {
		return nil, err
	}
	found := *o
	if found.Cert.Name = name; name == "" {
		found.Cert.Name = o.certName()
		if err := runStep(ctx, r, out, "Request the Let's Encrypt certificate", "", certbotCommand(found)); err != nil {
			return nil, err
		}
	}
	files, err := CertificateFiles(found, now)
	if err != nil {
		return nil, fmt.Errorf("the certificate of certbot can't be used: %w", err)
	}
	o.Cert.Name = found.Cert.Name
	return files, nil
}

func certbotCommand(o Options) []string {
	command := []string{
		"certbot", "certonly", "--non-interactive", "--agree-tos", "--keep-until-expiring",
		"-m", o.Cert.Email, "--cert-name", o.Cert.Name, "-d", o.Hostname,
	}
	if o.Cert.Webroot != "" {
		command = append(command, "--webroot", "-w", o.Cert.Webroot)
	} else {
		command = append(command, "--standalone")
	}
	if o.Cert.Staging {
		command = append(command, "--staging")
	}
	return command
}

// RenewalNote warns if nothing on this machine renews certificates.
func RenewalNote(ctx context.Context, r Runner) string {
	var timers bytes.Buffer
	if err := r.Run(ctx, nil, &timers, "systemctl", "list-timers", "--all", "--no-pager"); err == nil && strings.Contains(timers.String(), "certbot") {
		return ""
	}
	if _, err := os.Stat(certbotCron); err == nil {
		return ""
	}
	return "Neither a timer nor a cron job of certbot was found. Make sure that \"certbot renew\" runs every day, or the certificate expires"
}
