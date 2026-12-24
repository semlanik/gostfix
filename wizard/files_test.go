package wizard

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Error(err)
	} else if info.Mode().Perm() != want {
		t.Errorf("%s has mode %o, want %o", path, info.Mode().Perm(), want)
	}
}

func planFiles(t *testing.T, o Options) map[string]File {
	t.Helper()
	files, err := Plan(o, testNow)
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]File{}
	for _, f := range files {
		result[f.Path] = f
	}
	return result
}

// install plans and writes o.
func install(t *testing.T, o Options) {
	t.Helper()
	files, err := Plan(o, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteFiles(o.DataDir, files); err != nil {
		t.Fatal(err)
	}
}

func TestInspectDataDirHandWritten(t *testing.T) {
	dir := writeHandWritten(t, handWritten)
	if err := os.Remove(filepath.Join(dir, "config", "main.ini")); err != nil {
		t.Fatal(err)
	}
	if got, err := InspectDataDir(dir); err != nil || got != DirInstalled {
		t.Errorf("InspectDataDir = %v, %v", got, err)
	}
}

func TestInspectDataDir(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "foreign", "x"), "")
	writeTestFile(t, filepath.Join(root, "installed", stateFile), "{}")
	if err := os.Mkdir(filepath.Join(root, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]DirState{
		"missing": DirNew, "empty": DirNew, "foreign": DirForeign, "installed": DirInstalled,
	} {
		if got, err := InspectDataDir(filepath.Join(root, name)); err != nil || got != want {
			t.Errorf("%s: %v, %v, want %v", name, got, err, want)
		}
	}
	if _, err := InspectDataDir(filepath.Join(root, "foreign", "x")); err == nil {
		t.Error("a file was accepted as directory")
	}
}

func TestStateRoundTrip(t *testing.T) {
	o := testOptions(t)
	o.MailboxMode = MailboxMultiple
	o.User.ExtraEmails = []string{"info@example.com"}
	o.MarkUserCreated()
	if err := SaveState(o.DataDir, o); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(o.DataDir, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(o.Mongo.Password)) || bytes.Contains(data, []byte(o.User.Password)) {
		t.Error("the state file contains a password")
	}
	assertMode(t, filepath.Join(o.DataDir, stateFile), 0600)

	got, err := LoadState(o.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if got.DataDir != o.DataDir || got.Domain != o.Domain || got.MailboxMode != MailboxMultiple || got.needsUser() ||
		len(got.User.ExtraEmails) != 1 || got.Cert != o.Cert {
		t.Errorf("got %+v", got)
	}

	writeTestFile(t, filepath.Join(o.DataDir, stateFile), "{}")
	if got, err := LoadState(o.DataDir); err != nil || got.WebPort != 443 || got.Mongo.Mode != MongoContainer {
		t.Errorf("no defaults for missing settings: %+v, %v", got, err)
	}

	writeTestFile(t, filepath.Join(o.DataDir, stateFile), "{broken")
	if _, err := LoadState(o.DataDir); err == nil {
		t.Error("a broken state file was accepted")
	}
}

func TestStateRestoresExternalPasswordAndCertificate(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017, User: "root", Password: "p@ss"}
	cert, key, err := GenerateSelfSigned(o.Hostname, o.Domain, testNow)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	o.Cert = CertOptions{Mode: CertFiles, CertFile: filepath.Join(source, "c.pem"), KeyFile: filepath.Join(source, "k.pem")}
	writeTestFile(t, o.Cert.CertFile, string(cert))
	writeTestFile(t, o.Cert.KeyFile, string(key))
	install(t, o)

	got, err := LoadState(o.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mongo.Password != "p@ss" || got.Cert.CertFile != o.Cert.CertFile {
		t.Errorf("got %+v", got)
	}

	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	if got, err = LoadState(o.DataDir); err != nil {
		t.Fatal(err)
	}
	if got.Cert.CertFile != filepath.Join(o.DataDir, "certs", "fullchain.pem") || got.Cert.KeyFile != filepath.Join(o.DataDir, "certs", "privkey.pem") {
		t.Errorf("certificate files = %+v", got.Cert)
	}
	planFiles(t, got)
}

func TestPlanContainer(t *testing.T) {
	o := testOptions(t)
	files := planFiles(t, o)
	for path, mode := range map[string]fs.FileMode{
		"config/main.ini": 0644, "config/gostfix.json": 0644, "config/main.cf": 0644, "config/master.cf": 0644, composeFile: 0644,
		"secrets/container-dbuser": 0644, "secrets/container-dbpassword": 0644,
		"certs/fullchain.pem": 0644, "certs/privkey.pem": 0600, stateFile: 0600,
	} {
		f, ok := files[path]
		if !ok || f.Mode != mode || len(f.Data) == 0 {
			t.Errorf("%s: present %v, mode %o, %d bytes", path, ok, f.Mode, len(f.Data))
		}
		if keep := strings.HasPrefix(path, "secrets/"); f.Keep != keep {
			t.Errorf("%s: Keep = %v, want %v", path, f.Keep, keep)
		}
		if bytes.Contains(f.Data, []byte(o.User.Password)) {
			t.Errorf("%s contains the password of the user", path)
		}
	}
	if len(files) != 10 {
		t.Errorf("%d files, want 10", len(files))
	}
	if string(files["secrets/container-dbuser"].Data) != "root" || string(files["secrets/container-dbpassword"].Data) != o.Mongo.Password {
		t.Error("wrong database credentials")
	}
}

func TestPlanDatabasePassword(t *testing.T) {
	o := testOptions(t)
	o.Mongo.Password = ""
	if _, err := Plan(o, testNow); err == nil {
		t.Error("planned a database without password")
	}

	o = testOptions(t)
	writeTestFile(t, filepath.Join(o.DataDir, "db", "WiredTiger"), "")
	if _, err := Plan(o, testNow); err == nil {
		t.Error("a new password can't work for an initialized database")
	}

	o = testOptions(t)
	install(t, o)
	writeTestFile(t, filepath.Join(o.DataDir, "db", "WiredTiger"), "")
	o.Mongo.Password = ""
	install(t, o)
	if data, _ := os.ReadFile(filepath.Join(o.DataDir, "secrets", "container-dbpassword")); string(data) != "mongo-p@ss" {
		t.Errorf("the password was replaced by %q", data)
	}
}

func TestPlanExternalLetsEncrypt(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017}
	o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.org", AgreeTOS: true}
	files := planFiles(t, o)
	if f, ok := files["secrets/external-dbpassword"]; !ok || f.Keep || len(f.Data) != 0 {
		t.Errorf("external password file: %v, %+v", ok, f)
	}
	if f, ok := files["secrets/external-dbuser"]; !ok || f.Keep || len(f.Data) != 0 {
		t.Errorf("external user file: %v, %+v", ok, f)
	}
	for path := range files {
		if strings.HasPrefix(path, "certs/") {
			t.Errorf("unexpected %s", path)
		}
	}
}

// The files of the database belong to the user of the MongoDB container.
func TestPlanUnreadableDatabase(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	o := testOptions(t)
	db := filepath.Join(o.DataDir, "db")
	writeTestFile(t, filepath.Join(db, "WiredTiger"), "")
	if err := os.Chmod(db, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(db, 0700) })
	if _, err := Plan(o, testNow); err == nil {
		t.Error("an unreadable database was taken for a missing one")
	}
}

func TestPlanCertificateFiles(t *testing.T) {
	o := testOptions(t)
	cert, key, err := GenerateSelfSigned(o.Hostname, o.Domain, testNow)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	o.Cert = CertOptions{Mode: CertFiles, CertFile: filepath.Join(source, "c.pem"), KeyFile: filepath.Join(source, "k.pem")}
	writeTestFile(t, o.Cert.CertFile, string(cert))
	writeTestFile(t, o.Cert.KeyFile, string(key))
	files := planFiles(t, o)
	if f := files["certs/fullchain.pem"]; f.Mode != 0644 || f.Keep || !bytes.Equal(f.Data, cert) {
		t.Errorf("certificate: mode %o, Keep %v", f.Mode, f.Keep)
	}
	if f := files["certs/privkey.pem"]; f.Mode != 0600 || f.Keep || !bytes.Equal(f.Data, key) {
		t.Errorf("key: mode %o, Keep %v", f.Mode, f.Keep)
	}

	o.Hostname = "other.example.org"
	if _, err := Plan(o, testNow); err == nil {
		t.Error("a certificate of another host was accepted")
	}
}

func TestPlanReusesSelfSignedCertificate(t *testing.T) {
	o := testOptions(t)
	install(t, o)
	files := planFiles(t, o)
	for _, path := range []string{"certs/fullchain.pem", "certs/privkey.pem"} {
		if _, ok := files[path]; ok {
			t.Errorf("%s is replaced, but the certificate is valid", path)
		}
	}

	// The new pair has to replace both files and work.
	assertReplaced := func(o Options, now time.Time) {
		t.Helper()
		files, err := Plan(o, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteFiles(o.DataDir, files); err != nil {
			t.Fatal(err)
		}
		cert, key := filepath.Join(o.DataDir, "certs", "fullchain.pem"), filepath.Join(o.DataDir, "certs", "privkey.pem")
		if _, _, err := LoadKeyPair(cert, key, o.Hostname, now.Add(31*24*time.Hour)); err != nil {
			t.Errorf("the installed pair doesn't work: %v", err)
		}
		assertMode(t, cert, 0644)
		assertMode(t, key, 0600)
	}
	assertReplaced(o, testNow.Add(800*24*time.Hour)) // expires soon
	o.Hostname = "mx.example.com"
	assertReplaced(o, testNow.Add(800*24*time.Hour))
}

func TestWriteFiles(t *testing.T) {
	// The containers need the modes whatever the umask of the user is.
	defer syscall.Umask(syscall.Umask(0077))
	dir := filepath.Join(t.TempDir(), "a", "data")
	files := []File{
		{Path: "config/x", Data: []byte("1"), Mode: 0644},
		{Path: "secrets/s", Data: []byte("1"), Mode: 0644, Keep: true},
		{Path: stateFile, Data: []byte("{}"), Mode: 0600},
	}
	if err := WriteFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]fs.FileMode{
		"": 0700, "config": 0755, "secrets": 0700, "certs": 0700, "mail": 0755, "queue": 0755, "db": 0755,
		"config/x": 0644, "secrets/s": 0644, stateFile: 0600,
	} {
		assertMode(t, filepath.Join(dir, path), mode)
	}

	files[0].Data, files[1].Data = []byte("2"), []byte("2")
	if err := WriteFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"config/x": "2", "secrets/s": "1"} {
		if got, _ := os.ReadFile(filepath.Join(dir, path)); string(got) != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "config")); len(entries) != 1 {
		t.Errorf("temporary files are left: %v", entries)
	}
}

func TestWriteFilesProtectsEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFiles(dir, []File{{Path: stateFile, Mode: 0600}}); err != nil {
		t.Fatal(err)
	}
	assertMode(t, dir, 0700)
}

// Everything below the directory relies on its mode, mail for example.
func TestWriteFilesProtectsExistingDirectory(t *testing.T) {
	for _, present := range []string{"notes.txt", stateFile} {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, present), "{}")
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := WriteFiles(dir, []File{{Path: "secrets/s", Mode: 0644}}); err != nil {
			t.Fatal(err)
		}
		assertMode(t, dir, 0700)
	}
}

func TestWriteFilesRejectsLinkedDirectories(t *testing.T) {
	for _, name := range []string{"config", "secrets", "mail"} {
		dir, outside := t.TempDir(), t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := WriteFiles(dir, []File{{Path: "config/x", Mode: 0644}, {Path: "secrets/s", Mode: 0644}}); err == nil {
			t.Errorf("a linked %s was accepted", name)
		}
		entries, _ := os.ReadDir(dir)
		if outsideEntries, _ := os.ReadDir(outside); len(outsideEntries) != 0 || len(entries) != 1 {
			t.Errorf("%s: files were written: %v, %v", name, entries, outsideEntries)
		}
	}

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "config"), "a file")
	if err := WriteFiles(dir, []File{{Path: "secrets/s", Mode: 0644}, {Path: "config/x", Mode: 0644}}); err == nil {
		t.Error("a file in place of a directory was accepted")
	}
}

func TestWriteFilesReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	write := func(content string) error {
		return WriteFiles(dir, []File{{Path: stateFile, Data: []byte(content), Mode: 0600}})
	}
	if err := write("old"); err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(filepath.Join(dir, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := write("new"); err != nil {
		t.Fatal(err)
	}
	if data, _ := io.ReadAll(old); string(data) != "old" {
		t.Errorf("the file was changed in place: %q", data)
	}

	// A directory in place of the file makes the replacement fail.
	writeTestFile(t, filepath.Join(dir, "config", "x", "y"), "")
	if err := WriteFiles(dir, []File{{Path: "config/x", Mode: 0644}}); err == nil {
		t.Error("a directory was replaced")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "config")); len(entries) != 1 {
		t.Errorf("temporary files are left: %v", entries)
	}
}

func TestWriteFilesProtectsForeignFiles(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, composeFile), "mine")
	files := []File{{Path: "config/x", Mode: 0644}, {Path: composeFile, Data: []byte("new"), Mode: 0644}}
	if err := WriteFiles(dir, files); err == nil {
		t.Error("a foreign file was replaced")
	}
	entries, _ := os.ReadDir(dir)
	data, _ := os.ReadFile(filepath.Join(dir, composeFile))
	if len(entries) != 1 || string(data) != "mine" {
		t.Errorf("the directory was changed: %v, %q", entries, data)
	}

	if err := WriteFiles(dir, []File{{Path: "config/x", Mode: 0644}}); err != nil {
		t.Errorf("no conflict, but: %v", err)
	}
}

func TestWriteFilesStaysInside(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"../x", "/x", "config/../../x", ""} {
		if err := WriteFiles(filepath.Join(root, "data"), []File{{Path: path, Mode: 0644}}); err == nil {
			t.Errorf("path %q was accepted", path)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "x")); err == nil {
		t.Error("a file was written outside of the directory")
	}
}

// A power loss after the next command must not bring the old content back.
func TestReplaceFileDurable(t *testing.T) {
	originalSync, originalRename := syncFile, renameFile
	t.Cleanup(func() { syncFile, renameFile = originalSync, originalRename })
	failure := errors.New("disk is full")
	for _, tt := range []struct {
		fail    string
		want    []string
		content string
	}{
		{"", []string{"sync file", "rename", "sync directory"}, "new"},
		{"sync file", []string{"sync file"}, "old"},
		{"sync directory", []string{"sync file", "rename", "sync directory"}, "new"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "file")
		writeTestFile(t, path, "old")
		var steps []string
		step := func(name string) error {
			steps = append(steps, name)
			if name == tt.fail {
				return failure
			}
			return nil
		}
		syncFile = func(f *os.File) error {
			if f.Name() == dir {
				return step("sync directory")
			}
			if data, _ := os.ReadFile(f.Name()); string(data) != "new" {
				t.Errorf("synced %q before it was written", data)
			}
			return step("sync file")
		}
		renameFile = func(from, to string) error {
			_ = step("rename")
			return os.Rename(from, to)
		}
		err := replaceFile(path, []byte("new"), 0600)
		if (tt.fail == "") != (err == nil) || err != nil && !errors.Is(err, failure) {
			t.Errorf("fail %q: %v", tt.fail, err)
		}
		if !slices.Equal(steps, tt.want) {
			t.Errorf("fail %q: steps %q, want %q", tt.fail, steps, tt.want)
		}
		if data, _ := os.ReadFile(path); string(data) != tt.content {
			t.Errorf("fail %q: content %q, want %q", tt.fail, data, tt.content)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Errorf("fail %q: temporary files are left: %v", tt.fail, entries)
		}
	}
}
