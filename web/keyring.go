package web

import (
	"sync"
	"time"

	"gostfix/mailcrypt"
)

// keyring has the keys of users who are signed in. They are only in memory.
type keyring struct {
	mu     sync.Mutex
	expire time.Duration // 0: sessions don't end by themselves
	users  map[string]*keyringUser
}

type keyringUser struct {
	key      *mailcrypt.AccountKey
	sessions map[string]*time.Timer
}

func newKeyring(expire time.Duration) *keyring {
	return &keyring{
		expire: expire,
		users:  make(map[string]*keyringUser),
	}
}

// touch registers a verified request of a session.
func (k *keyring) touch(user, token string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.touchLocked(user, token)
}

func (k *keyring) touchLocked(user, token string) {
	if user == "" || token == "" {
		return
	}

	u := k.users[user]
	if u == nil {
		u = &keyringUser{sessions: make(map[string]*time.Timer)}
		k.users[user] = u
	}

	oldTimer := u.sessions[token]
	if oldTimer != nil {
		oldTimer.Stop()
	}
	if k.expire <= 0 {
		u.sessions[token] = nil
		return
	}

	// A stopped timer may already be running, so the callback checks its pointer.
	var timer *time.Timer
	timer = time.AfterFunc(k.expire, func() {
		k.mu.Lock()
		defer k.mu.Unlock()

		u := k.users[user]
		if u == nil || u.sessions[token] != timer {
			return
		}
		k.removeLocked(user, token)
	})
	u.sessions[token] = timer
}

// put registers a session and sets the key of the user, if key isn't nil.
func (k *keyring) put(user, token string, key *mailcrypt.AccountKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.touchLocked(user, token)
	if key != nil {
		if u := k.users[user]; u != nil {
			u.key = key
		}
	}
}

// get returns nil if there is no key.
func (k *keyring) get(user string) *mailcrypt.AccountKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	if u := k.users[user]; u != nil {
		return u.key
	}
	return nil
}

// lock forgets the key but not the sessions: the password was set without the old
// one, only the recovery key opens the mails now.
func (k *keyring) lock(user string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if u := k.users[user]; u != nil {
		u.key = nil
	}
}

// remove ends a session. The key goes with the last one of the user.
func (k *keyring) remove(user, token string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.removeLocked(user, token)
}

// removeOthers ends all sessions of the user but one.
func (k *keyring) removeOthers(user, token string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if u := k.users[user]; u != nil {
		for other := range u.sessions {
			if other != token {
				k.removeLocked(user, other)
			}
		}
	}
}

func (k *keyring) removeLocked(user, token string) {
	u := k.users[user]
	if u == nil {
		return
	}
	timer, ok := u.sessions[token]
	if !ok {
		return
	}
	if timer != nil {
		timer.Stop()
	}
	delete(u.sessions, token)
	if len(u.sessions) == 0 {
		delete(k.users, user)
	}
}
