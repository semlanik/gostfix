// Package mailcrypt has the keys of encrypted mailboxes. Every account has one
// AccountKey, which is stored locked with the password and with a recovery key.
// It locks the private keys of the mailboxes. Their public keys are enough to
// seal a mail, so nobody has to be signed in when it arrives.
package mailcrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

var (
	ErrLocked  = errors.New("the password or recovery key doesn't open the keys")
	ErrDamaged = errors.New("sealed data is damaged or belongs elsewhere")
)

const (
	keySize  = 32
	saltSize = 16

	// RFC 9106, the second recommended option.
	argonTime    = 3
	argonMemory  = 64 << 10 // KiB
	argonThreads = 4

	// A changed database must not make a login use all the memory.
	maxArgonTime   = 16
	maxArgonMemory = 256 << 10
	maxThreads     = 16
)

// argonMutex: each run needs a lot of memory.
var argonMutex sync.Mutex

// AccountKey opens the private keys of all mailboxes of an account.
type AccountKey struct{ secret [keySize]byte }

// String keeps the key out of logs.
func (k *AccountKey) String() string { return "AccountKey" }

// GoString is String for %#v.
func (k *AccountKey) GoString() string { return "AccountKey" }

// PasswordLock is an AccountKey that is locked with a password.
type PasswordLock struct {
	Salt    []byte `bson:"salt"`
	Time    uint32 `bson:"time"`
	Memory  uint32 `bson:"memory"`
	Threads uint8  `bson:"threads"`
	Data    []byte `bson:"data"`
}

// MailboxKey is the key pair of a mailbox. Private is locked with the AccountKey.
type MailboxKey struct {
	ID      string `bson:"id"`
	Public  []byte `bson:"public"`
	Private []byte `bson:"private"`
}

// PrivateKey opens what was sealed with a MailboxKey.
type PrivateKey struct{ key hpke.PrivateKey }

func NewAccountKey() *AccountKey {
	k := &AccountKey{}
	_, _ = rand.Read(k.secret[:]) // never fails, see crypto/rand
	return k
}

// LockWithPassword uses a new salt every time.
func (k *AccountKey) LockWithPassword(user, password string) (PasswordLock, error) {
	l := PasswordLock{Salt: make([]byte, saltSize), Time: argonTime, Memory: argonMemory, Threads: argonThreads}
	_, _ = rand.Read(l.Salt)
	var err error
	l.Data, err = lock(l.derive(password), "password", user, k.secret[:])
	return l, err
}

// Open returns ErrLocked if the password is wrong.
func (l PasswordLock) Open(user, password string) (*AccountKey, error) {
	if l.Time == 0 || l.Time > maxArgonTime || l.Memory == 0 || l.Memory > maxArgonMemory ||
		l.Threads == 0 || l.Threads > maxThreads || len(l.Salt) < saltSize {
		return nil, fmt.Errorf("%w: invalid parameters", ErrLocked)
	}
	return openAccount(l.derive(password), "password", user, l.Data)
}

func (l PasswordLock) derive(password string) []byte {
	argonMutex.Lock()
	defer argonMutex.Unlock()
	return argon2.IDKey([]byte(password), l.Salt, l.Time, l.Memory, l.Threads, keySize)
}

// recoveryEncoding has no characters that look like others in capitals.
var recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

const recoverySize = 20

// NewRecoveryKey returns 160 random bits as eight groups of four characters.
func NewRecoveryKey() string {
	random := make([]byte, recoverySize)
	_, _ = rand.Read(random)
	text := recoveryEncoding.EncodeToString(random)
	var groups []string
	for ; len(text) > 0; text = text[4:] {
		groups = append(groups, text[:4])
	}
	return strings.Join(groups, "-")
}

// recoverySecret accepts what a person may type.
func recoverySecret(user, recovery string) ([]byte, error) {
	text := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '\t', '\r', '\n':
			return -1
		case '0':
			return 'O'
		case '1':
			return 'I'
		}
		return r
	}, strings.ToUpper(recovery))
	random, err := recoveryEncoding.DecodeString(text)
	if err != nil || len(random) != recoverySize {
		return nil, ErrLocked
	}
	// The key is random, it needs no slow function like a password.
	return hkdf.Key(sha256.New, random, nil, "gostfix recovery\x00"+user, keySize)
}

func (k *AccountKey) LockWithRecoveryKey(user, recovery string) ([]byte, error) {
	secret, err := recoverySecret(user, recovery)
	if err != nil {
		return nil, err
	}
	return lock(secret, "recovery", user, k.secret[:])
}

// OpenWithRecoveryKey returns ErrLocked if the recovery key is wrong.
func OpenWithRecoveryKey(user, recovery string, data []byte) (*AccountKey, error) {
	secret, err := recoverySecret(user, recovery)
	if err != nil {
		return nil, err
	}
	return openAccount(secret, "recovery", user, data)
}

func openAccount(secret []byte, purpose, user string, data []byte) (*AccountKey, error) {
	plain, err := unlock(secret, purpose, user, data)
	if err != nil || len(plain) != keySize {
		return nil, ErrLocked
	}
	k := &AccountKey{}
	copy(k.secret[:], plain)
	return k, nil
}

func kem() hpke.KEM { return hpke.DHKEM(ecdh.X25519()) }

// NewMailboxKey returns a new key pair, its private key is locked with k.
func (k *AccountKey) NewMailboxKey(user, email string) (MailboxKey, error) {
	private, err := kem().GenerateKey()
	if err != nil {
		return MailboxKey{}, err
	}
	plain, err := private.Bytes()
	if err != nil {
		return MailboxKey{}, err
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	m := MailboxKey{ID: hex.EncodeToString(id), Public: private.PublicKey().Bytes()}
	m.Private, err = lock(k.secret[:], "mailbox", mailboxOwner(user, email, m.ID), plain)
	return m, err
}

// OpenMailboxKey returns ErrLocked if k doesn't belong to m.
func (k *AccountKey) OpenMailboxKey(user, email string, m MailboxKey) (*PrivateKey, error) {
	plain, err := unlock(k.secret[:], "mailbox", mailboxOwner(user, email, m.ID), m.Private)
	if err != nil {
		return nil, ErrLocked
	}
	private, err := kem().NewPrivateKey(plain)
	if err != nil {
		return nil, err
	}
	return &PrivateKey{private}, nil
}

func mailboxOwner(user, email, id string) string { return user + "\x00" + email + "\x00" + id }

// TextsOf is the place of the texts of a mail, see Seal.
func TextsOf(mailID string) string { return "texts\x00" + mailID }

// AttachmentOf is the place of the content of an attachment, see Seal.
func AttachmentOf(attachmentID string) string { return "attachment\x00" + attachmentID }

// FileName is the name of the file of an attachment.
func FileName(attachmentID string, sealed bool) string {
	if sealed {
		return attachmentID + ".sealed"
	}
	return attachmentID
}

func info(place string) []byte { return []byte("gostfix mail 1\x00" + place) }

// Seal encrypts with a random key of its own. The result only opens with the
// same place, so stored data can't be exchanged.
func (m MailboxKey) Seal(place string, plain []byte) ([]byte, error) {
	public, err := kem().NewPublicKey(m.Public)
	if err != nil {
		return nil, fmt.Errorf("public key of the mailbox: %w", err)
	}
	return hpke.Seal(public, hpke.HKDFSHA256(), hpke.AES256GCM(), info(place), plain)
}

// Open returns ErrDamaged if anything was changed.
func (p *PrivateKey) Open(place string, sealed []byte) ([]byte, error) {
	plain, err := hpke.Open(p.key, hpke.HKDFSHA256(), hpke.AES256GCM(), info(place), sealed)
	if err != nil {
		return nil, ErrDamaged
	}
	return plain, nil
}

func newGCM(secret []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// lock encrypts a key. It only opens for the same purpose and owner.
func lock(secret []byte, purpose, owner string, plain []byte) ([]byte, error) {
	gcm, err := newGCM(secret)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, nil, plain, []byte(purpose+"\x00"+owner)), nil
}

func unlock(secret []byte, purpose, owner string, data []byte) ([]byte, error) {
	gcm, err := newGCM(secret)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, data, []byte(purpose+"\x00"+owner))
}
