package db

import (
	"context"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gostfix/common"
	"gostfix/config"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/bson"
)

// Two users add the same address at the same moment, only one gets it, and the
// map of postfix names the same owner as the database.
func TestAddressHasOneOwner(t *testing.T) {
	c := newCryptTest(t)
	vm := vmailbox.NewVMailboxLMDB()
	if err := vm.Open(filepath.Join(t.TempDir(), "vmailbox.lmdb")); err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	c.s.vmailbox = vm
	c.s.ensureUnique(context.Background())
	users := []string{"one@example.com", "two@example.com", "three@example.com", "four@example.com"}
	for _, user := range users {
		if err := c.s.AddUser(user, "password1", ""); err != nil {
			t.Fatal(err)
		}
	}

	errs := make([]error, len(users))
	var wg sync.WaitGroup
	for i, user := range users {
		wg.Go(func() { errs[i] = c.s.AddEmail(user, "info@example.com") })
	}
	wg.Wait()
	added := 0
	for _, err := range errs {
		if err == nil {
			added++
		} else if !errors.Is(err, ErrEmailExists) {
			t.Errorf("AddEmail: %v", err)
		}
	}
	if added != 1 {
		t.Errorf("%d users got the address", added)
	}
	want, err := c.s.emailOwners(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	delete(want, cryptUser) // were added without the map
	delete(want, cryptMailbox)
	if got, err := vm.ReadAll(); err != nil || !maps.Equal(got, want) || got["info@example.com"] == "" {
		t.Errorf("map %v, %v, database %v", got, err, want)
	}

	// The index doesn't mind users without an address.
	for _, user := range []string{"x", "y"} {
		if _, err := c.s.emailsCollection.InsertOne(context.Background(), bson.M{"user": user, "email": bson.A{}}); err != nil {
			t.Error(err)
		}
	}
}

// Older versions let two users have the same address. Everything else is still
// protected then.
func TestIndexesWithDuplicate(t *testing.T) {
	c := newCryptTest(t)
	ctx := context.Background()
	for _, user := range []string{"x@example.com", "y@example.com"} {
		if _, err := c.s.emailsCollection.InsertOne(ctx, bson.M{"user": user, "email": bson.A{user, "both@example.com"}}); err != nil {
			t.Fatal(err)
		}
	}
	c.s.ensureUnique(ctx)
	if _, err := c.s.emailsCollection.InsertOne(ctx, bson.M{"user": "x@example.com"}); err == nil {
		t.Error("a user has two lists of addresses")
	}
}

// New mail must not wait while a password is hashed, and nothing gets lost if the
// account changes meanwhile.
func TestChangeAccount(t *testing.T) {
	c := newCryptTest(t)
	c.stop() // a conversion uses the same lock and changes the account, too
	ctx := context.Background()
	calls := 0
	err := c.s.changeAccount(ctx, cryptUser, func(a *account) (*accountKeys, bson.M, error) {
		if !c.s.sealing.TryLock() {
			t.Error("the delivery is locked")
		} else {
			c.s.sealing.Unlock()
		}
		if calls++; calls == 1 {
			if _, _, err := c.s.SetEncryption(cryptUser, cryptPassword, cryptMailbox, true); err != nil {
				t.Error(err)
			}
		}
		return a.Keys, bson.M{"fullname": "New"}, nil
	})
	if err != nil || calls != 2 {
		t.Errorf("%v after %d calls", err, calls)
	}
	info, err := c.s.GetUserInfo(cryptUser)
	if err != nil || info.FullName != "New" {
		t.Errorf("%+v, %v", info, err)
	}

	calls = 0
	err = c.s.changeAccount(ctx, cryptUser, func(a *account) (*accountKeys, bson.M, error) {
		calls++
		if _, _, err := c.s.SetEncryption(cryptUser, cryptPassword, cryptMailbox, calls%2 == 0); err != nil {
			t.Error(err)
		}
		return a.Keys, bson.M{"fullname": "Newer"}, nil
	})
	if !errors.Is(err, common.ErrUserChanged) || calls != changeAttempts {
		t.Errorf("%v after %d calls", err, calls)
	}
}

// Both mailboxes are switched on at once: only the keys that are stored count.
func TestRecoveryKeyOfParallelSwitch(t *testing.T) {
	c := newCryptTest(t)
	recovery := make([]string, 2)
	var wg sync.WaitGroup
	for i, email := range []string{cryptUser, cryptMailbox} {
		wg.Go(func() {
			var err error
			if recovery[i], _, err = c.s.SetEncryption(cryptUser, cryptPassword, email, true); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if (recovery[0] == "") == (recovery[1] == "") {
		t.Fatalf("recovery keys %q", recovery)
	}
	if _, err := c.s.RecoverKeys(cryptUser, cryptPassword, recovery[0]+recovery[1]); err != nil {
		t.Errorf("the recovery key doesn't work: %v", err)
	}
}

func TestConnectHasTimeout(t *testing.T) {
	database, err := Connect(config.DatabaseConfig{Type: "mongodb", Internal: config.DatabaseServerConfig{Host: "127.0.0.1", Port: 1}}) // connects later
	if err != nil {
		t.Fatal(err)
	}
	defer database.Client().Disconnect(context.Background())
	if timeout := database.Client().Timeout(); timeout == nil || *timeout != operationTimeout {
		t.Errorf("timeout = %v", timeout)
	}
}

func TestTokensEndWithUserAndPassword(t *testing.T) {
	c := newCryptTest(t)
	ctx := context.Background()
	const user = "bob@example.com"
	tokens := func() int64 {
		n, err := c.s.tokensCollection.CountDocuments(ctx, bson.M{"user": user})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	signIn := func() {
		if _, err := c.s.tokensCollection.InsertOne(ctx, bson.M{"user": user, "token": bson.A{}}); err != nil {
			t.Fatal(err)
		}
	}
	signIn() // of an earlier user with this name
	if err := c.s.AddUser(user, "password1", "Bob"); err != nil || tokens() != 0 {
		t.Fatalf("AddUser = %v, %d tokens", err, tokens())
	}
	signIn()
	if err := c.s.UpdateUser(user, "", "Bob Smith"); err != nil || tokens() != 1 {
		t.Errorf("a new name: %v, %d tokens", err, tokens())
	}
	if err := c.s.UpdateUser(user, "password2", ""); err != nil || tokens() != 0 {
		t.Errorf("a new password: %v, %d tokens", err, tokens())
	}
	signIn()
	if err := c.s.RemoveUser(user); err != nil || tokens() != 0 {
		t.Errorf("RemoveUser: %v, %d tokens", err, tokens())
	}
}

type brokenMap struct{ vmailbox.VMailboxUtil }

func (brokenMap) Add(string, string) error { return errors.New("disk full") }

// Postfix wouldn't know the address, so the user must not have it either.
func TestAddressWithoutMapIsTakenBack(t *testing.T) {
	c := newCryptTest(t)
	c.s.vmailbox = brokenMap{}
	if err := c.s.AddEmail(cryptUser, "info@example.com"); err == nil {
		t.Error("the error isn't reported")
	}
	if emails, err := c.s.GetEmails(cryptUser); err != nil || slices.Contains(emails, "info@example.com") {
		t.Errorf("%q, %v", emails, err)
	}
}

func TestAttachmentBeforeLoad(t *testing.T) {
	content, openErr := []byte("text"), errors.New("damaged")
	a := &Attachment{ReadSeekCloser: sealedFile{io.NopCloser(nil)}, Sealed: true, sealed: strings.NewReader("sealed"),
		open: func([]byte) ([]byte, error) { return content, openErr }}
	_, readErr := a.Read(make([]byte, 1))
	_, seekErr := a.Seek(0, io.SeekEnd)
	if readErr == nil || seekErr == nil {
		t.Errorf("Read %v, Seek %v", readErr, seekErr)
	}
	if err := a.Load(); !errors.Is(err, openErr) {
		t.Errorf("Load = %v", err)
	}
	a.sealed, openErr = strings.NewReader("sealed"), nil
	if err := a.Load(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(a); err != nil || string(got) != "text" {
		t.Errorf("%q, %v", got, err)
	}
	if err := (&Attachment{ReadSeekCloser: sealedFile{io.NopCloser(nil)}}).Close(); err != nil {
		t.Errorf("Close before Load: %v", err)
	}
}
