package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gostfix/wizard"
)

const (
	certbotHost = "mail.example.com"
	certonly    = "certbot certonly"
)

// certbotDir replaces the directory of certbot and lets the test be root.
func certbotDir(t *testing.T) {
	t.Helper()
	dir, root := wizard.LetsEncryptDir, wizard.IsRoot
	wizard.LetsEncryptDir, wizard.IsRoot = t.TempDir(), func() bool { return true }
	t.Cleanup(func() { wizard.LetsEncryptDir, wizard.IsRoot = dir, root })
}

// issue is what certbot does. It returns the certificate.
func issue(t *testing.T) string {
	t.Helper()
	cert, key, err := wizard.GenerateSelfSigned(certbotHost, "example.com", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live, renewal := filepath.Join(wizard.LetsEncryptDir, "live", certbotHost), filepath.Join(wizard.LetsEncryptDir, "renewal")
	if err := errors.Join(os.MkdirAll(live, 0700), os.MkdirAll(renewal, 0755)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(live, "fullchain.pem"), string(cert))
	writeFile(t, filepath.Join(live, "privkey.pem"), string(key))
	writeFile(t, filepath.Join(renewal, certbotHost+".conf"), "")
	return string(cert)
}

func hookFile(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return filepath.Join(wizard.LetsEncryptDir, "renewal-hooks", "deploy", "gostfix-"+hex.EncodeToString(sum[:4]))
}

func hookExists() bool {
	hooks, err := filepath.Glob(filepath.Join(wizard.LetsEncryptDir, "renewal-hooks", "deploy", "gostfix*"))
	return err != nil || len(hooks) > 0
}

// issues makes the certbot of docker issue a certificate.
func issues(t *testing.T, docker *fakeDocker) {
	docker.hook = func(command string) {
		if strings.HasPrefix(command, certonly) && !(docker.broken != nil && docker.broken(command)) {
			issue(t)
		}
	}
}

// behindNginx are the answers for a new installation with a certificate that is found or requested.
func behindNginx(dir string, request bool) []string {
	answers := []string{dir, "example.com", "", "2", "", "", "", "", "1", "", "1", "", "", "alice@example.com", "", "", "", "1", ""}
	if request {
		answers = append(answers, "admin@example.com", "y", "1")
	}
	return append(answers, "y")
}

func TestCertificateNewBehindNginx(t *testing.T) {
	for _, flags := range [][]string{nil, {"-no-start"}} {
		certbotDir(t)
		dir := filepath.Join(t.TempDir(), "data")
		docker := &fakeDocker{dir: dir, removed: true}
		issues(t, docker)
		out, err := runWizard(t, docker, flags, behindNginx(dir, true)...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if flags == nil {
			inOrder(t, docker, "docker build", certonly+" --non-interactive --agree-tos --keep-until-expiring -m admin@example.com --cert-name "+certbotHost+" -d "+certbotHost+" --standalone", "--force-recreate")
			contains(t, out, "Let's Encrypt for "+certbotHost+", "+certbotHost+" of the certbot")
		}
		if cert := read(t, wizard.LetsEncryptDir, "live", certbotHost, "fullchain.pem"); read(t, dir, "certs", "fullchain.pem") != cert {
			t.Error("the certificate isn't in the data directory")
		}
		if !strings.Contains(read(t, dir, "gostfixwizard.json"), `"name": "`+certbotHost+`"`) || !hookExists() {
			t.Error("the certificate isn't renewed")
		}
		contains(t, read(t, dir, "compose.yaml"), "127.0.0.1:65200:65200")
		contains(t, out, "proxy_pass https://127.0.0.1:65200;", "server_name "+certbotHost)
		if strings.Contains(read(t, dir, "compose.yaml"), "certbot") {
			t.Error("certbot is in a container")
		}
	}
}

func TestCertificateFound(t *testing.T) {
	certbotDir(t)
	cert := issue(t)
	dir := filepath.Join(t.TempDir(), "data")
	docker := &fakeDocker{dir: dir, removed: true}
	if out, err := runWizard(t, docker, nil, behindNginx(dir, false)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.has(certonly) || read(t, dir, "certs", "fullchain.pem") != cert {
		t.Errorf("the certificate wasn't used: %q", docker.commands)
	}
}

func TestCertificateNewFails(t *testing.T) {
	for _, part := range []string{certonly, "docker build"} {
		certbotDir(t)
		dir := filepath.Join(t.TempDir(), "data")
		docker := &fakeDocker{dir: dir, removed: true}
		docker.fail = part
		out, err := runWizard(t, docker, nil, behindNginx(dir, true)...)
		if err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("%s: %v\n%s", part, err, out)
		}
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) || hookExists() {
			t.Errorf("%s: something was written", part)
		}
		if part != certonly && docker.has(certonly) {
			t.Error("a certificate was requested for nothing")
		}
	}
}

func TestCertificateLeaveNeedsRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	dir, docker := withCertbot(t)
	source(t, buildB)
	hooks := filepath.Dir(hookFile(""))
	if err := os.Chmod(hooks, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(hooks, 0755)
	leave := append(append([]string{dir, "3"}, slices.Repeat([]string{""}, 13)...), "3", "y")
	if out, err := runWizard(t, docker, nil, leave...); err == nil || !strings.Contains(err.Error(), "sudo") || docker.has("docker stop") {
		t.Errorf("%v\n%s", err, out)
	}
}

// withCertbot is an installation with a certificate of the certbot of this machine.
func withCertbot(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	certbotDir(t)
	issue(t)
	dir := filepath.Join(t.TempDir(), "data")
	firstInstallation(t, behindNginx(dir, false)...)
	writeFile(t, filepath.Join(dir, "db", "WiredTiger"), "users")
	return dir, &fakeDocker{dir: dir}
}

func TestCertificateUpdateRefused(t *testing.T) {
	for name, breaks := range map[string]func(*testing.T, *fakeDocker){
		"no certbot": func(_ *testing.T, f *fakeDocker) { f.fail = "certbot --version" },
		"not root":   func(*testing.T, *fakeDocker) { wizard.IsRoot = func() bool { return false } },
		"foreign hook": func(t *testing.T, f *fakeDocker) {
			writeFile(t, hookFile(f.dir), "#!/bin/sh\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := withCertbot(t)
			source(t, buildB)
			breaks(t, docker)
			before := snapshot(t, filepath.Dir(dir))
			out, err := runWizard(t, docker, nil, dir, "2", "y")
			if err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
				t.Errorf("%v\n%s", err, out)
			}
			onlyRead(t, &fakeDocker{}, filepath.Dir(dir), before)
			if docker.has("docker stop") || docker.has("docker build") {
				t.Errorf("%q", docker.commands)
			}
		})
	}
}

func TestCertificateLeaveAndGoBack(t *testing.T) {
	dir, docker := withCertbot(t)
	source(t, buildB)
	// Settings: everything stays, only the certificate is self-signed.
	if out, err := runWizard(t, docker, nil, append(append([]string{dir, "3"}, slices.Repeat([]string{""}, 13)...), "3", "y")...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if hookExists() || strings.Contains(read(t, dir, "gostfixwizard.json"), `"name"`) {
		t.Error("certbot still knows gostfix")
	}
	renewed := issue(t)
	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !hookExists() || read(t, dir, "certs", "fullchain.pem") != renewed {
		t.Error("the certificate isn't the present one of certbot")
	}
}

// oldCertbot is an installation of an older wizard, with certbot in a container.
func oldCertbot(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir, docker := existing(t)
	certbotDir(t)
	editState(t, dir, func(state map[string]any) {
		state["cert"] = map[string]any{"mode": "letsencrypt", "email": "admin@example.com", "agreeTos": true}
	})
	if err := errors.Join(os.RemoveAll(filepath.Join(dir, "certs")), os.Mkdir(filepath.Join(dir, "letsencrypt"), 0755)); err != nil {
		t.Fatal(err)
	}
	docker.certbot = true
	source(t, buildB)
	return dir, docker
}

// E-mail and terms are asked again because certbot has another account here.
var oldCertbotUpdate = []string{"2", "admin@example.com", "y", "1", "y"}

func TestCertificateOldContainer(t *testing.T) {
	dir, docker := oldCertbot(t)
	issues(t, docker)
	out, err := runWizard(t, docker, nil, append([]string{dir}, oldCertbotUpdate...)...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "docker build", "docker stop c", certonly, "docker stop -t 60 ", "--remove-orphans")
	contains(t, out, filepath.Join(dir, "letsencrypt")+" belongs to")
	if !hookExists() || docker.certbot {
		t.Error("the host's certbot isn't used")
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil || hookExists() {
		t.Errorf("hook exists: %v, %v\n%s", hookExists(), err, out)
	}
}

func TestCertificateOldContainerFails(t *testing.T) {
	dir, docker := oldCertbot(t)
	docker.fail = certonly
	out, err := runWizard(t, docker, nil, append([]string{dir}, oldCertbotUpdate...)...)
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || docker.stopped || !docker.certbot {
		t.Errorf("certbot runs: %v, %v\n%s", docker.certbot, err, out)
	}
	if len(backups(t, dir)) != 0 || hookExists() {
		t.Error("something was changed")
	}
}

func TestPortsAreChecked(t *testing.T) {
	existingDir, docker := existing(t)
	old := checkPorts
	defer func() { checkPorts = old }()
	var present *wizard.Options
	checkPorts = func(o wizard.Options, p *wizard.Options) error {
		present = p
		return errors.New("port in use")
	}
	dir := filepath.Join(t.TempDir(), "data")
	if out, err := runWizard(t, &fakeRunner{}, nil, firstRun(dir)...); err == nil || present != nil {
		t.Errorf("%v, %+v\n%s", err, present, out)
	}
	dir = existingDir
	source(t, buildB)
	out, err := runWizard(t, docker, nil, dir, "2", "y")
	if err == nil || docker.has("docker build") || docker.stopped || present == nil || present.WebPort != 443 {
		t.Errorf("%v, %+v\n%s", err, present, out)
	}
	docker.mongo = newFakeMongo("8.0") // still runs
	docker.stopped = true
	if _, err := runWizard(t, docker, nil, dir, "2", "y"); err == nil || present != nil {
		t.Errorf("stopped containers have no ports: %v, %+v", err, present)
	}
}
