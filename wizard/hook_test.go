package wizard

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const hookHost = "mail.example.com"

// hookOptions has a certificate of certbot and a data directory that needs quotes.
func hookOptions(t *testing.T) Options {
	t.Helper()
	letsEncrypt(t)
	issue(t, hookHost, hookHost, realIssuer, testClock())
	o := testOptions(t)
	o.DataDir = filepath.Join(t.TempDir(), "my 'data' $HOME")
	o.Cert = CertOptions{Mode: CertLetsEncrypt, Name: hookHost}
	if err := os.MkdirAll(filepath.Join(o.DataDir, "certs"), 0700); err != nil {
		t.Fatal(err)
	}
	return o
}

func runHook(t *testing.T, dataDir, name string) error {
	t.Helper()
	cmd := exec.Command(hookPath(dataDir))
	cmd.Env = append(os.Environ(), "RENEWED_LINEAGE="+filepath.Join(LetsEncryptDir, "live", name))
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	return err
}

func foreignHook(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(hookDir(), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, "#!/bin/sh\n")
}

func TestHookCopies(t *testing.T) {
	o := hookOptions(t)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time the files are replaced
		issue(t, hookHost, hookHost, realIssuer, testClock())
		if err := runHook(t, o.DataDir, hookHost); err != nil {
			t.Fatal(err)
		}
		for file, mode := range map[string]os.FileMode{keyFile: 0600, certFile: 0644} {
			want, _ := os.ReadFile(filepath.Join(LetsEncryptDir, "live", hookHost, filepath.Base(file)))
			got, err := os.ReadFile(filepath.Join(o.DataDir, file))
			if err != nil || string(got) != string(want) {
				t.Errorf("%s isn't the certificate of certbot: %v", file, err)
			}
			info, err := os.Lstat(filepath.Join(o.DataDir, file))
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != mode {
				t.Errorf("%s: %v, %v", file, info, err)
			}
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(o.DataDir, "certs")); len(entries) != 2 {
		t.Errorf("files are left: %v", entries)
	}
}

func TestHookIgnoresOtherCertificates(t *testing.T) {
	o := hookOptions(t)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	if err := runHook(t, o.DataDir, "other.example.com"); err != nil {
		t.Error(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(o.DataDir, "certs")); len(entries) != 0 {
		t.Errorf("copied: %v", entries)
	}
}

func TestHookFailsWithoutDataDirectory(t *testing.T) {
	o := hookOptions(t)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(o.DataDir); err != nil {
		t.Fatal(err)
	}
	if runHook(t, o.DataDir, hookHost) == nil {
		t.Error("certbot doesn't notice that nothing was copied")
	}
}

func TestHookOfAndRemove(t *testing.T) {
	o := hookOptions(t)
	check := func(dir, want string) {
		t.Helper()
		if name, err := HookOf(dir); err != nil || name != want {
			t.Errorf("HookOf = %q, %v, want %q", name, err, want)
		}
	}
	remove := func(dir string, stays bool) {
		t.Helper()
		if err := RemoveHook(dir); err != nil || exists(hookPath(o.DataDir)) != stays {
			t.Errorf("exists = %v, %v", exists(hookPath(o.DataDir)), err)
		}
	}
	check(o.DataDir, "")
	remove(o.DataDir, false)
	foreignHook(t, hookPath(o.DataDir))
	check(o.DataDir, "")
	remove(o.DataDir, true)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	check(o.DataDir, hookHost)
	check(o.DataDir+"2", "")
	remove(o.DataDir+"2", true)
	remove(o.DataDir, false)
}

func TestCheckHook(t *testing.T) {
	o := hookOptions(t)
	without := o
	without.Cert = CertOptions{Mode: CertSelfSigned}
	hooked := false
	check := func(name string, o Options, fails bool) {
		t.Helper()
		if err := CheckHook(o, hooked); (err != nil) != fails {
			t.Errorf("%s: %v", name, err)
		}
	}
	check("no hook", o, false)
	check("no hook, not needed", without, false)
	foreignHook(t, hookPath(o.DataDir))
	check("foreign", o, true)
	check("foreign, not needed", without, false)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	check("own", o, false)
	check("own, to be removed", without, false)

	if os.Getuid() == 0 {
		return // root may write everywhere
	}
	dir := hookDir()
	defer os.Chmod(dir, 0755)
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	check("not writable", o, true)
	check("not writable, to be removed", without, true)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	check("unknown", o, true)
	check("unknown, not needed", without, false)
	if err := RemoveHook(o.DataDir); err != nil {
		t.Error(err)
	}
	hooked = true
	check("unknown, but there should be one", without, true)
}

// Two installations, and the hook of an older wizard.
func TestHooksOfSeveralInstallations(t *testing.T) {
	o := hookOptions(t)
	other := o
	other.DataDir, other.Cert.Name = t.TempDir(), "other.example.com"
	if err := os.Mkdir(filepath.Join(other.DataDir, "certs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, installed := range []Options{o, other} {
		if err := InstallHook(installed); err != nil {
			t.Fatal(err)
		}
	}
	names := func(want, wantOther string) {
		t.Helper()
		name, err := HookOf(o.DataDir)
		otherName, otherErr := HookOf(other.DataDir)
		if name != want || otherName != wantOther || err != nil || otherErr != nil {
			t.Errorf("hooks %q, %v and %q, %v", name, err, otherName, otherErr)
		}
	}
	names(hookHost, "other.example.com")
	if err := RemoveHook(o.DataDir); err != nil {
		t.Fatal(err)
	}
	names("", "other.example.com")

	old := strings.ReplaceAll(string(RenderHook(o)), "mktemp", "echo")
	writeTestFile(t, oldHookPath(), old)
	names(hookHost, "other.example.com")
	if err := InstallHook(other); err != nil || !exists(oldHookPath()) {
		t.Errorf("the old hook belongs to the first one: %v", err)
	}
	if err := InstallHook(o); err != nil || exists(oldHookPath()) {
		t.Errorf("the old hook stays: %v", err)
	}
	names(hookHost, "other.example.com")
	writeTestFile(t, oldHookPath(), old)
	if err := RemoveHook(o.DataDir); err != nil || exists(oldHookPath()) || exists(hookPath(o.DataDir)) {
		t.Errorf("a hook stays: %v", err)
	}
}

// Somebody else puts a link in the place of a directory after the installation.
func TestHookRefusesOtherDirectories(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, dir, target string){
		"certs is a link": func(t *testing.T, dir, target string) {
			if err := errors.Join(os.Remove(filepath.Join(dir, "certs")), os.Symlink(target, filepath.Join(dir, "certs"))); err != nil {
				t.Fatal(err)
			}
		},
		"certs is a link to nowhere": func(t *testing.T, dir, target string) {
			if err := errors.Join(os.Remove(filepath.Join(dir, "certs")), os.Symlink(filepath.Join(target, "none"), filepath.Join(dir, "certs"))); err != nil {
				t.Fatal(err)
			}
		},
		"the data directory is a link": func(t *testing.T, dir, target string) {
			if err := errors.Join(os.Mkdir(filepath.Join(target, "certs"), 0700), os.RemoveAll(dir), os.Symlink(target, dir)); err != nil {
				t.Fatal(err)
			}
		},
		"others may write": func(t *testing.T, dir, _ string) {
			if err := os.Chmod(filepath.Join(dir, "certs"), 0777); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := hookOptions(t)
			if err := InstallHook(o); err != nil {
				t.Fatal(err)
			}
			issue(t, hookHost, hookHost, realIssuer, testClock())
			target := t.TempDir()
			change(t, o.DataDir, target)
			if runHook(t, o.DataDir, hookHost) == nil {
				t.Error("the hook copied the key")
			}
			for _, dir := range []string{target, filepath.Join(target, "certs"), filepath.Join(o.DataDir, "certs")} {
				if files, _ := filepath.Glob(filepath.Join(dir, "*.pem")); len(files) > 0 {
					t.Errorf("written: %q", files)
				}
			}
		})
	}
}

// A data directory may be a link on purpose.
func TestHookWithLinkedDataDirectory(t *testing.T) {
	o := hookOptions(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(o.DataDir, link); err != nil {
		t.Fatal(err)
	}
	o.DataDir = link
	issue(t, hookHost, hookHost, realIssuer, testClock())
	if err := errors.Join(CheckHook(o, false), InstallHook(o), runHook(t, o.DataDir, hookHost)); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(link, keyFile)) {
		t.Error("nothing was copied")
	}
}

func TestCheckHookNeedsSafeDirectory(t *testing.T) {
	o := hookOptions(t)
	without := o
	without.Cert = CertOptions{Mode: CertSelfSigned}
	for _, dir := range []string{filepath.Join(o.DataDir, "certs"), o.DataDir} {
		if err := os.Chmod(dir, 0770); err != nil {
			t.Fatal(err)
		}
		if err := CheckHook(o, false); err == nil || !strings.Contains(err.Error(), "chown") {
			t.Errorf("%s: %v", dir, err)
		}
		if err := CheckHook(without, false); err != nil {
			t.Errorf("without certbot: %v", err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckHook(o, false); err != nil {
		t.Error(err)
	}
	o.DataDir = filepath.Join(o.DataDir, "new")
	if err := CheckHook(o, false); err != nil {
		t.Errorf("a new directory: %v", err)
	}
}

// Whoever owned the directory before may have left a link in it.
func TestCheckHookRefusesLinks(t *testing.T) {
	for name, target := range map[string]string{"another directory": t.TempDir(), "nowhere": filepath.Join(t.TempDir(), "none")} {
		o := hookOptions(t)
		certs := filepath.Join(o.DataDir, "certs")
		if err := errors.Join(os.Remove(certs), os.Symlink(target, certs)); err != nil {
			t.Fatal(err)
		}
		if err := CheckHook(o, false); err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Errorf("certs links to %s: %v", name, err)
		}
		if strings.Contains(string(RenderHook(o)), target) {
			t.Errorf("the hook writes to %s", target)
		}
	}
	o := hookOptions(t)
	o.DataDir = filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(o.DataDir+"-none", o.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := CheckHook(o, false); err == nil {
		t.Error("a data directory that is a link to nowhere is accepted")
	}
}
