package mailcrypt

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	testUser  = "alice@example.com"
	testEmail = "info@example.com"
)

func TestPasswordLock(t *testing.T) {
	k := NewAccountKey()
	first, err := k.LockWithPassword(testUser, "secret")
	if err != nil {
		t.Fatal(err)
	}
	second, err := k.LockWithPassword(testUser, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first.Salt, second.Salt) || len(first.Salt) < 16 {
		t.Error("the salt has to be new every time")
	}
	if bytes.Contains(first.Data, k.secret[:]) {
		t.Error("the key is readable")
	}
	got, err := first.Open(testUser, "secret")
	if err != nil || *got != *k {
		t.Fatalf("Open: %v", err)
	}
	if _, err := first.Open(testUser, "Secret"); !errors.Is(err, ErrLocked) {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := first.Open("bob@example.com", "secret"); !errors.Is(err, ErrLocked) {
		t.Errorf("lock of another user: %v", err)
	}
	for name, change := range map[string]func(*PasswordLock){
		"no time":      func(l *PasswordLock) { l.Time = 0 },
		"much time":    func(l *PasswordLock) { l.Time = 1 << 30 },
		"no memory":    func(l *PasswordLock) { l.Memory = 0 },
		"much memory":  func(l *PasswordLock) { l.Memory = 1 << 30 },
		"no threads":   func(l *PasswordLock) { l.Threads = 0 },
		"much threads": func(l *PasswordLock) { l.Threads = 255 },
		"short salt":   func(l *PasswordLock) { l.Salt = l.Salt[:8] },
		"time+1":       func(l *PasswordLock) { l.Time = 17 },
		"memory+1":     func(l *PasswordLock) { l.Memory = 256<<10 + 1 },
		"threads+1":    func(l *PasswordLock) { l.Threads = 17 },
		"salt-1":       func(l *PasswordLock) { l.Salt = l.Salt[:15] },
		"no data":      func(l *PasswordLock) { l.Data = nil },
		"empty":        func(l *PasswordLock) { *l = PasswordLock{} },
	} {
		l := first
		change(&l)
		if _, err := l.Open(testUser, "secret"); !errors.Is(err, ErrLocked) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRecoveryKey(t *testing.T) {
	k := NewAccountKey()
	recovery := NewRecoveryKey()
	if !regexp.MustCompile(`^([A-Z2-7]{4}-){7}[A-Z2-7]{4}$`).MatchString(recovery) || recovery == NewRecoveryKey() {
		t.Fatalf("NewRecoveryKey() = %q", recovery)
	}
	data, err := k.LockWithRecoveryKey(testUser, recovery)
	if err != nil {
		t.Fatal(err)
	}
	mistyped := strings.NewReplacer("O", "0", "I", "1").Replace(recovery)
	for _, typed := range []string{recovery, strings.ToLower(recovery), strings.ReplaceAll(recovery, "-", ""), " " + strings.ReplaceAll(recovery, "-", " ") + "\n", mistyped} {
		if got, err := OpenWithRecoveryKey(testUser, typed, data); err != nil || *got != *k {
			t.Errorf("%q: %v", typed, err)
		}
	}
	for _, wrong := range []string{"", "x", NewRecoveryKey(), recovery + "AAAA", recovery[:len(recovery)-1], "ä" + recovery} {
		if _, err := OpenWithRecoveryKey(testUser, wrong, data); !errors.Is(err, ErrLocked) {
			t.Errorf("%q: %v", wrong, err)
		}
	}
	if _, err := OpenWithRecoveryKey("bob@example.com", recovery, data); !errors.Is(err, ErrLocked) {
		t.Errorf("another user: %v", err)
	}
}

func TestMailboxKey(t *testing.T) {
	k := NewAccountKey()
	m, err := k.NewMailboxKey(testUser, testEmail)
	if err != nil {
		t.Fatal(err)
	}
	private, err := k.OpenMailboxKey(testUser, testEmail, m)
	if err != nil {
		t.Fatal(err)
	}
	other, err := k.NewMailboxKey(testUser, testEmail)
	if err != nil || other.ID == m.ID || bytes.Equal(other.Public, m.Public) {
		t.Fatalf("a second key pair: %v", err)
	}
	exchanged := m
	exchanged.Private = other.Private
	for name, open := range map[string]func() (*PrivateKey, error){
		"another account key": func() (*PrivateKey, error) { return NewAccountKey().OpenMailboxKey(testUser, testEmail, m) },
		"another user":        func() (*PrivateKey, error) { return k.OpenMailboxKey("bob@example.com", testEmail, m) },
		"another mailbox":     func() (*PrivateKey, error) { return k.OpenMailboxKey(testUser, testUser, m) },
		"another pair":        func() (*PrivateKey, error) { return k.OpenMailboxKey(testUser, testEmail, exchanged) },
	} {
		if _, err := open(); !errors.Is(err, ErrLocked) {
			t.Errorf("%s: %v", name, err)
		}
	}

	for _, plain := range [][]byte{nil, []byte("text"), bytes.Repeat([]byte("0123456789"), 300000)} {
		sealed, err := m.Seal(TextsOf("1"), plain)
		if err != nil {
			t.Fatal(err)
		}
		again, err := m.Seal(TextsOf("1"), plain)
		if err != nil || bytes.Equal(sealed, again) {
			t.Errorf("the same text has to give other data: %v", err)
		}
		if got, err := private.Open(TextsOf("1"), sealed); err != nil || !bytes.Equal(got, plain) {
			t.Errorf("%d bytes: %v", len(plain), err)
		}
		for _, place := range []string{TextsOf("2"), AttachmentOf("1"), ""} {
			if _, err := private.Open(place, sealed); !errors.Is(err, ErrDamaged) {
				t.Errorf("place %q: %v", place, err)
			}
		}
	}

	sealed, _ := m.Seal(TextsOf("1"), []byte("text"))
	otherPrivate, err := k.OpenMailboxKey(testUser, testEmail, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherPrivate.Open(TextsOf("1"), sealed); !errors.Is(err, ErrDamaged) {
		t.Errorf("another private key: %v", err)
	}
	for i := range sealed {
		changed := slices.Clone(sealed)
		changed[i] ^= 0x01
		if _, err := private.Open(TextsOf("1"), changed); !errors.Is(err, ErrDamaged) {
			t.Errorf("byte %d changed: %v", i, err)
		}
		if _, err := private.Open(TextsOf("1"), sealed[:i]); !errors.Is(err, ErrDamaged) {
			t.Errorf("cut after %d bytes: %v", i, err)
		}
	}
	if _, err := (MailboxKey{}).Seal(TextsOf("1"), nil); err == nil {
		t.Error("sealed without a key")
	}
}

func TestKeysAreNotPrinted(t *testing.T) {
	k := NewAccountKey()
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if got := fmt.Sprintf(format, k); got != "AccountKey" {
			t.Errorf("%s prints %q", format, got)
		}
	}
}
