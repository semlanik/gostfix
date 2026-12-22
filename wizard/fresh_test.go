package wizard

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testClock is for functions that look at the real time.
func testClock() time.Time { return time.Now() }

func TestFreshIgnoresOldContent(t *testing.T) {
	o := installed(t, nil)
	if !o.hasMongoPassword() {
		t.Fatal("the password of the installation isn't found")
	}
	if _, planned := planFiles(t, o)[certFile]; planned {
		t.Fatal("the certificate is still valid")
	}
	o.Fresh = true
	if o.hasMongoPassword() {
		t.Error("the old password counts")
	}
	files := planFiles(t, o)
	if _, planned := files[certFile]; !planned {
		t.Error("the new installation gets no certificate")
	}
	if string(files["secrets/container-dbpassword"].Data) != o.Mongo.Password {
		t.Error("the new installation gets no password")
	}
	o.Mongo.Password = ""
	if _, err := Plan(o, testNow); err == nil {
		t.Error("planned a database without password")
	}
}

func TestPlanReplacesEmptyPassword(t *testing.T) {
	o := installed(t, nil)
	path := filepath.Join(o.DataDir, "secrets", "container-dbpassword")
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if o.hasMongoPassword() {
		t.Error("an empty file isn't a password")
	}
	if _, err := Plan(o, testNow); err == nil {
		t.Error("a new password doesn't open the existing database")
	}
	if err := os.Remove(filepath.Join(o.DataDir, "db", "WiredTiger")); err != nil {
		t.Fatal(err)
	}
	install(t, o)
	if data, _ := os.ReadFile(path); string(data) != o.Mongo.Password {
		t.Errorf("the empty password was kept: %q", data)
	}
}

func TestInspectDataDirRecognizesFiles(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, composeFile), "services: {web: {image: nginx}}\n")
	if state, _ := InspectDataDir(dir); state != DirForeign {
		t.Errorf("a foreign compose project is %v", state)
	}
	writeTestFile(t, filepath.Join(dir, composeFile), "services: {gostfix: {image: \"gostfix:local\"}}\n")
	if state, _ := InspectDataDir(dir); state != DirInstalled {
		t.Errorf("our compose project is %v", state)
	}
	o := testOptions(t)
	install(t, o)
	os.Remove(filepath.Join(o.DataDir, composeFile))
	os.Remove(filepath.Join(o.DataDir, stateFile))
	if state, _ := InspectDataDir(o.DataDir); state != DirInstalled {
		t.Errorf("all configuration files are there, but it's %v", state)
	}
}
