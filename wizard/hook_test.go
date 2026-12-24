package wizard

import (
	"os"
	"os/exec"
	"path/filepath"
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

func runHook(t *testing.T, name string) error {
	t.Helper()
	cmd := exec.Command(hookPath())
	cmd.Env = append(os.Environ(), "RENEWED_LINEAGE="+filepath.Join(LetsEncryptDir, "live", name))
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	return err
}

func foreignHook(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(hookPath()), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, hookPath(), "#!/bin/sh\n")
}

func TestHookCopies(t *testing.T) {
	o := hookOptions(t)
	if err := InstallHook(o); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time the files are replaced
		issue(t, hookHost, hookHost, realIssuer, testClock())
		if err := runHook(t, hookHost); err != nil {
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
	if err := runHook(t, "other.example.com"); err != nil {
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
	if runHook(t, hookHost) == nil {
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
		if err := RemoveHook(dir); err != nil || exists(hookPath()) != stays {
			t.Errorf("exists = %v, %v", exists(hookPath()), err)
		}
	}
	check(o.DataDir, "")
	remove(o.DataDir, false)
	foreignHook(t)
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
	foreignHook(t)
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
	dir := filepath.Dir(hookPath())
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
