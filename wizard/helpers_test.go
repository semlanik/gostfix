package wizard

import (
	"path/filepath"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

// testOptions returns valid options: MongoDB container, one mailbox per
// account, self-signed certificate.
func testOptions(t *testing.T) Options {
	t.Helper()
	o := DefaultOptions()
	o.DataDir = filepath.Join(t.TempDir(), "data")
	o.SourceDir = t.TempDir()
	o.Domain = "example.com"
	o.Hostname = "mail.example.com"
	o.Mongo.Password = "mongo-p@ss"
	o.User = UserOptions{Email: "alice@example.com", FullName: "Alice A", Password: "alice-password"}
	o.Cert = CertOptions{Mode: CertSelfSigned}
	return o
}
