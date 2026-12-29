package db

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"gostfix/common"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func newSendingTest(t *testing.T) (*cryptTest, vmailbox.VMailboxUtil) {
	t.Helper()
	c := newCryptTest(t)
	vm := vmailbox.NewVMailboxLMDB()
	if err := vm.Open(filepath.Join(t.TempDir(), "vmailbox.lmdb")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vm.Close() })
	c.s.vmailbox = vm
	if corrected, err := c.s.SyncAddresses(t.Context()); err != nil || corrected != 2 {
		t.Fatalf("SyncAddresses: corrected %d, error %v", corrected, err)
	}
	return c, vm
}

func wantMap(t *testing.T, vm vmailbox.VMailboxUtil, want map[string]string) {
	t.Helper()
	got, err := vm.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("map %v, want %v", got, want)
	}
}

func TestSendingFlag(t *testing.T) {
	c, vm := newSendingTest(t)
	initial := map[string]string{cryptUser: cryptUser, cryptMailbox: cryptUser}
	wantMap(t, vm, initial)
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || len(got) != 0 {
		t.Fatalf("ReceiveOnly: %v, %v", got, err)
	}

	for range 2 {
		if err := c.s.SetSending(cryptUser, cryptMailbox, false); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || !slices.Equal(got, []string{cryptMailbox}) {
		t.Errorf("ReceiveOnly: %v, %v", got, err)
	}
	wantMap(t, vm, map[string]string{cryptUser: cryptUser, cryptMailbox: vmailbox.NoSender})
	if got, err := c.s.GetEmails(cryptUser); err != nil || len(got) != 2 ||
		!slices.Contains(got, cryptUser) || !slices.Contains(got, cryptMailbox) {
		t.Errorf("GetEmails: %v, %v", got, err)
	}

	if err := c.s.SetSending(cryptUser, cryptMailbox, true); err != nil {
		t.Fatal(err)
	}
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || len(got) != 0 {
		t.Errorf("ReceiveOnly: %v, %v", got, err)
	}
	wantMap(t, vm, initial)
}

func TestSendingOfOthers(t *testing.T) {
	c, _ := newSendingTest(t)
	if err := c.s.AddUser("bob@example.com", "password1", ""); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ user, email string }{
		{"bob@example.com", cryptMailbox},
		{cryptUser, "nobody@example.com"},
		{"nobody@example.com", cryptMailbox},
	} {
		if err := c.s.SetSending(change.user, change.email, false); !errors.Is(err, common.ErrUnknownMailbox) {
			t.Errorf("SetSending(%q, %q): %v", change.user, change.email, err)
		}
	}
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || len(got) != 0 {
		t.Errorf("ReceiveOnly: %v, %v", got, err)
	}
}

func TestSyncCorrectsMap(t *testing.T) {
	c, vm := newSendingTest(t)
	if err := c.s.SetSending(cryptUser, cryptMailbox, false); err != nil {
		t.Fatal(err)
	}
	if err := vm.Add(cryptMailbox, cryptUser); err != nil {
		t.Fatal(err)
	}
	if err := vm.Remove(cryptUser); err != nil {
		t.Fatal(err)
	}
	if err := vm.Add("stale@example.com", cryptUser); err != nil {
		t.Fatal(err)
	}
	if corrected, err := c.s.SyncAddresses(t.Context()); err != nil || corrected != 3 {
		t.Fatalf("SyncAddresses: corrected %d, error %v", corrected, err)
	}
	want := map[string]string{cryptUser: cryptUser, cryptMailbox: vmailbox.NoSender}
	wantMap(t, vm, want)
	if corrected, err := c.s.SyncAddresses(t.Context()); err != nil || corrected != 0 {
		t.Errorf("SyncAddresses: corrected %d, error %v", corrected, err)
	}
}

func TestNewAddressesAreInMap(t *testing.T) {
	c, vm := newSendingTest(t)
	want := map[string]string{cryptUser: cryptUser, cryptMailbox: cryptUser}
	if err := c.s.AddUser("bob@example.com", "password1", ""); err != nil {
		t.Fatal(err)
	}
	want["bob@example.com"] = "bob@example.com"
	wantMap(t, vm, want)
	if err := c.s.AddEmail("bob@example.com", "shop@example.com"); err != nil {
		t.Fatal(err)
	}
	want["shop@example.com"] = "bob@example.com"
	wantMap(t, vm, want)
	if err := c.s.RemoveUser("bob@example.com"); err != nil {
		t.Fatal(err)
	}
	delete(want, "bob@example.com")
	delete(want, "shop@example.com")
	wantMap(t, vm, want)
}

func TestRemovedAddressCanSendAgain(t *testing.T) {
	c, vm := newSendingTest(t)
	if err := c.s.SetSending(cryptUser, cryptMailbox, false); err != nil {
		t.Fatal(err)
	}
	if err := c.s.RemoveEmail(cryptUser, cryptMailbox); err != nil {
		t.Fatal(err)
	}
	wantMap(t, vm, map[string]string{cryptUser: cryptUser})
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || len(got) != 0 {
		t.Errorf("ReceiveOnly: %v, %v", got, err)
	}
	if err := c.s.AddEmail(cryptUser, cryptMailbox); err != nil {
		t.Fatal(err)
	}
	wantMap(t, vm, map[string]string{cryptUser: cryptUser, cryptMailbox: cryptUser})
}

// An older gostfix removes an address without its flag.
func TestAddressWithOldFlagCanSend(t *testing.T) {
	c, vm := newSendingTest(t)
	if _, err := c.s.emailsCollection.UpdateOne(t.Context(), bson.M{"user": cryptUser},
		bson.M{"$set": bson.M{receiveOnly: bson.A{"old@example.com"}}}); err != nil {
		t.Fatal(err)
	}
	if err := c.s.AddEmail(cryptUser, "old@example.com"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.s.ReceiveOnly(cryptUser); err != nil || len(got) != 0 {
		t.Errorf("ReceiveOnly: %v, %v", got, err)
	}
	if _, err := c.s.SyncAddresses(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantMap(t, vm, map[string]string{cryptUser: cryptUser, cryptMailbox: cryptUser, "old@example.com": cryptUser})
}

type lateMap struct {
	vmailbox.VMailboxUtil
	once bool
}

func (m *lateMap) Remove(email string) error {
	if err := m.VMailboxUtil.Remove(email); err != nil {
		return err
	}
	if !m.once {
		m.once = true
		if err := m.VMailboxUtil.Add(email, cryptUser); err != nil {
			return err
		}
	}
	return nil
}

func TestSyncDuringRemoval(t *testing.T) {
	c, vm := newSendingTest(t)
	c.s.vmailbox = &lateMap{VMailboxUtil: vm}
	if err := c.s.RemoveEmail(cryptUser, cryptMailbox); err != nil {
		t.Fatal(err)
	}
	wantMap(t, vm, map[string]string{cryptUser: cryptUser})
}
