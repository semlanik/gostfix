package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/config"
	"gostfix/db"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestNewAddresses(t *testing.T) {
	mgr := &fakeManager{}
	password := func() (string, error) { return "password1", nil }
	var out bytes.Buffer
	if err := run([]string{"user", "add", "John@Example.com"}, mgr, password, nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"email", "add", "john@example.com", "Info@Example.com"}, mgr, nil, nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(mgr.addedUsers) != 1 || mgr.addedUsers[0] != "john@example.com:password1" {
		t.Errorf("users %q", mgr.addedUsers)
	}
	if emails, err := mgr.GetEmails("john@example.com"); err != nil || strings.Join(emails, " ") != "info@example.com" {
		t.Errorf("%q, %v", emails, err)
	}
	for _, address := range []string{"john", "a/b@example.com", "a b@example.com", ""} {
		if run([]string{"user", "add", address}, mgr, password, nil, &out) == nil || run([]string{"email", "add", "john@example.com", address}, mgr, nil, nil, &out) == nil {
			t.Errorf("%q is accepted", address)
		}
	}
	for _, bad := range []string{"", "1234567", strings.Repeat("x", 73)} {
		if run([]string{"user", "add", "eve@example.com"}, mgr, func() (string, error) { return bad, nil }, nil, &out) == nil {
			t.Errorf("a typed password of %d bytes is accepted", len(bad))
		}
		if run([]string{"user", "add", "eve@example.com", "-password-stdin"}, mgr, nil, strings.NewReader(bad+"\n"), &out) == nil {
			t.Errorf("a password of %d bytes from stdin is accepted", len(bad))
		}
	}
}

func TestStorageOptions(t *testing.T) {
	dir := t.TempDir()
	mailboxes := filepath.Join(dir, "vmailbox.lmdb")
	addresses := vmailbox.NewVMailboxLMDB()
	if err := addresses.Open(mailboxes); err != nil {
		t.Fatal(err)
	}
	_ = addresses.Close()

	var warnings bytes.Buffer
	opts, err := storageOptions(config.Manage{MailDir: dir, Attachments: dir, MailboxMap: mailboxes}, &warnings)
	if err != nil || len(opts) != 4 || warnings.Len() > 0 {
		t.Errorf("%d options, %v, %q", len(opts), err, warnings.String())
	}
	opts, err = storageOptions(config.Manage{Attachments: filepath.Join(dir, "none")}, &warnings)
	if err != nil || len(opts) != 2 || !strings.Contains(warnings.String(), filepath.Join(dir, "none")) {
		t.Errorf("%d options, %v, %q", len(opts), err, warnings.String())
	}
	if _, err := storageOptions(config.Manage{Attachments: dir, MailboxMap: dir}, &warnings); err == nil {
		t.Error("no error for a map that can't be opened")
	}
}

// Users are changed with everything that belongs to them.
func TestStorageWithOptions(t *testing.T) {
	uri := os.Getenv("GOSTFIX_TEST_MONGODB")
	if uri == "" {
		t.Skip("GOSTFIX_TEST_MONGODB isn't set")
	}
	ctx := context.Background()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	database := client.Database("gostfix_test_" + rand.Text())
	t.Cleanup(func() { _ = database.Drop(ctx); _ = client.Disconnect(ctx) })

	const bob = "bob@example.com"
	dir, attachments := t.TempDir(), t.TempDir()
	addresses := filepath.Join(dir, "vmailbox.lmdb")
	created := vmailbox.NewVMailboxLMDB()
	if err := errors.Join(created.Open(addresses), created.Close()); err != nil {
		t.Fatal(err)
	}
	opts, err := storageOptions(config.Manage{MailboxMode: config.MailboxModeSingle, MailDir: dir, Attachments: attachments, MailboxMap: addresses}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := db.NewStorageFromDatabase(database, opts...)
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.AddUser(bob, "password1", ""); err != nil {
		t.Fatal(err)
	}
	if err := storage.AddEmail(bob, "info@example.com"); !errors.Is(err, db.ErrSingleMailbox) {
		t.Errorf("a second address: %v", err)
	}
	if found, err := vmailbox.Contains(addresses, bob); !found || err != nil {
		t.Errorf("postfix doesn't know the address: %v", err)
	}
	file := filepath.Join(attachments, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	mail := &common.Mail{Header: &common.MailHeader{}, Body: &common.MailBody{Attachments: []*common.AttachmentHeader{{Id: "file"}}}}
	if err := errors.Join(storage.SaveMail(bob, common.Inbox, mail, false), storage.RemoveUser(bob)); err != nil {
		t.Fatal(err)
	}
	if found, err := vmailbox.Contains(addresses, bob); found || err != nil {
		t.Errorf("postfix still knows the address: %v", err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the attachment stays: %v", err)
	}
}

func TestDatabaseConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.json")
	for _, external := range []string{"true", "false"} {
		content := `{"useExternal": ` + external + `, "databases": {"gostfix": {"type": "mongodb", "internal": {"host": "inside", "port": 1}, "external": {"host": "outside", "port": 2}}}}`
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := databaseConfig(config.Manage{ServiceConfig: path})
		want := map[string]string{"true": "mongodb://outside:2", "false": "mongodb://inside:1"}[external]
		if err != nil || cfg.GetURI() != want {
			t.Errorf("useExternal %s: %s, %v", external, cfg.GetURI(), err)
		}
	}
}

func TestCheckTLS(t *testing.T) {
	dir := t.TempDir()
	pair := func(name string) (cert, key string) {
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
		if err != nil {
			t.Fatal(err)
		}
		pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		cert, key = filepath.Join(dir, name+".cert"), filepath.Join(dir, name+".key")
		for path, block := range map[string]*pem.Block{cert: {Type: "CERTIFICATE", Bytes: der}, key: {Type: "PRIVATE KEY", Bytes: pkcs8}} {
			if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return cert, key
	}
	// Neither configuration nor database are asked.
	check := func(args ...string) error {
		return dispatch(context.Background(), append([]string{"check-tls"}, args...), nil, nil, nil, nil, nil)
	}
	cert, key := pair("a")
	_, other := pair("b")
	if err := check(cert, key); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{{cert, other}, {cert, dir}, {cert}, nil} {
		if check(args...) == nil {
			t.Errorf("%q: no error", args)
		}
	}
}
