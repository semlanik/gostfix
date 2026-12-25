package web

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"gostfix/mailcrypt"
)

func TestKeyringPutGet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(0)
		key := &mailcrypt.AccountKey{}
		k.put("alice", "token", key)

		if got := k.get("alice"); got != key {
			t.Fatalf("get returned %p, want %p", got, key)
		}
		if got := k.get("bob"); got != nil {
			t.Fatalf("get for another user returned %p, want nil", got)
		}
	})
}

func TestKeyringKeyLastsUntilLastSessionRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(0)
		key := &mailcrypt.AccountKey{}
		k.touch("alice", "A")
		k.put("alice", "B", key)

		k.remove("alice", "B")
		if got := k.get("alice"); got != key {
			t.Fatalf("key removed with a session remaining: got %p, want %p", got, key)
		}
		k.remove("alice", "A")
		if got := k.get("alice"); got != nil {
			t.Fatalf("key survived removal of the last session: got %p", got)
		}
	})
}

func TestKeyringRemoveOthers(t *testing.T) {
	k := newKeyring(0)
	key := &mailcrypt.AccountKey{}
	k.touch("bob", "A")
	for _, token := range []string{"A", "B", "C"} {
		k.put("alice", token, key)
	}
	k.removeOthers("alice", "B")
	if _, kept := k.users["alice"].sessions["B"]; !kept || len(k.users["alice"].sessions) != 1 || k.get("alice") != key {
		t.Errorf("sessions %v", k.users["alice"].sessions)
	}
	if k.users["bob"] == nil {
		t.Error("another user lost the session")
	}
}

func TestKeyringPutNilKeepsKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(0)
		key := &mailcrypt.AccountKey{}
		k.put("alice", "A", key)
		k.put("alice", "B", nil)

		if got := k.get("alice"); got != key {
			t.Fatalf("nil key replaced the existing key: got %p, want %p", got, key)
		}
	})
}

func TestKeyringExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(time.Hour)
		key := &mailcrypt.AccountKey{}
		k.put("alice", "token", key)

		time.Sleep(50 * time.Minute)
		k.touch("alice", "token")
		time.Sleep(50 * time.Minute)
		if got := k.get("alice"); got != key {
			t.Fatalf("key expired before the renewed session: got %p, want %p", got, key)
		}

		time.Sleep(61 * time.Minute)
		if got := k.get("alice"); got != nil {
			t.Fatalf("key survived session expiry: got %p", got)
		}
		if len(k.users) != 0 {
			t.Fatalf("expired user remains in keyring: %d entries", len(k.users))
		}
	})
}

func TestKeyringNoExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(0)
		key := &mailcrypt.AccountKey{}
		k.put("alice", "token", key)

		time.Sleep(1000 * time.Hour)
		if got := k.get("alice"); got != key {
			t.Fatalf("key expired without an expiry: got %p, want %p", got, key)
		}
	})
}

func TestKeyringEmptyAndUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(time.Hour)
		key := &mailcrypt.AccountKey{}
		k.touch("", "token")
		k.touch("alice", "")
		k.put("", "token", key)
		k.put("alice", "", key)
		if len(k.users) != 0 {
			t.Fatalf("empty user or token registered an entry: %d entries", len(k.users))
		}

		k.remove("", "token")
		k.remove("alice", "")
		k.remove("unknown", "token")
		k.put("alice", "token", key)
		k.remove("alice", "unknown")
		k.remove("unknown", "token")
		if got := k.get("alice"); got != key {
			t.Fatalf("unknown removal affected a session: got %p, want %p", got, key)
		}
	})
}

func TestKeyringConcurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(time.Minute)
		key := &mailcrypt.AccountKey{}
		users := []string{"alice", "bob", "carol"}
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			user := users[i%len(users)]
			token := string(rune('a' + i))
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					k.touch(user, token)
					k.put(user, token, key)
					_ = k.get(user)
					if j%3 == 0 {
						k.remove(user, token)
					}
					if j%10 == 0 { // the timers fire while others go on
						time.Sleep(time.Minute)
					}
				}
			}()
		}
		wg.Wait()
	})
}

func TestKeyringSessionsExpireSeparately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newKeyring(time.Hour)
		key := &mailcrypt.AccountKey{}
		k.put("alice", "A", key)
		time.Sleep(30 * time.Minute)
		k.touch("alice", "B")
		time.Sleep(45 * time.Minute)
		k.mu.Lock()
		sessions := len(k.users["alice"].sessions)
		k.mu.Unlock()
		if k.get("alice") != key || sessions != 1 {
			t.Error("the first session took the key with it")
		}
		time.Sleep(30 * time.Minute)
		if k.get("alice") != nil {
			t.Error("the key is still there")
		}
	})
}
