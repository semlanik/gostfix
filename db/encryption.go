package db

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/protobuf/proto"
)

// WithEncryptionForbidden keeps users from turning on the encryption of a
// mailbox. Encrypted ones stay as they are and can be turned off.
func WithEncryptionForbidden(forbidden bool) StorageOption {
	return func(s *Storage) {
		s.encryptionForbidden = forbidden
	}
}

// accountKeys is the field "keys" of a user. It exists as long as the user has a
// mailbox that is or was encrypted.
type accountKeys struct {
	// Revision is random and new in every version of the keys. Updates have to
	// name the one they are based on.
	Revision  string                 `bson:"revision"`
	Password  mailcrypt.PasswordLock `bson:"password"`
	Recovery  []byte                 `bson:"recovery"`
	Mailboxes []mailboxKey           `bson:"mailboxes"`
}

type mailboxKey struct {
	mailcrypt.MailboxKey `bson:",inline"`
	Email                string `bson:"email"`
	State                string `bson:"state"`
}

// sealsNew tells whether new mails are encrypted.
func (m mailboxKey) sealsNew() bool {
	return m.State == common.EncryptionSealing || m.State == common.EncryptionOn
}

// sealedTexts is the field "sealed" of an encrypted mail. All attachments of a
// mail with it are in encrypted files, all others are readable.
type sealedTexts struct {
	Key   string `bson:"key"` // ID of the MailboxKey
	Texts []byte `bson:"texts"`
}

type mailTexts struct {
	Plain string `bson:"plain"`
	Rich  string `bson:"rich"`
}

// account is what a change of the keys is based on.
type account struct {
	User     string       `bson:"user"`
	Password string       `bson:"password"`
	Keys     *accountKeys `bson:"keys"`
}

func (a *account) mailbox(email string) int {
	if a.Keys == nil {
		return -1
	}
	return slices.IndexFunc(a.Keys.Mailboxes, func(m mailboxKey) bool { return m.Email == email })
}

func (s *Storage) account(ctx context.Context, user string) (*account, error) {
	a := &account{}
	err := s.usersCollection.FindOne(ctx, bson.M{"user": user},
		options.FindOne().SetProjection(bson.M{"user": 1, "password": 1, "keys": 1})).Decode(a)
	return a, err
}

// saveAccount replaces the keys and sets the other fields, if nobody changed the
// password or the keys since a was read. Other processes don't know s.sealing.
func (s *Storage) saveAccount(ctx context.Context, a *account, keys *accountKeys, set bson.M) error {
	filter := bson.M{"user": a.User, "password": a.Password, "keys": nil}
	if a.Keys != nil {
		delete(filter, "keys")
		filter["keys.revision"] = a.Keys.Revision
	}
	fields := bson.M{}
	for name, value := range set {
		fields[name] = value
	}
	update := bson.M{}
	if keys == nil || len(keys.Mailboxes) == 0 {
		update["$unset"] = bson.M{"keys": 1}
	} else {
		saved := *keys
		saved.Revision = rand.Text()
		fields["keys"] = saved
	}
	if len(fields) > 0 {
		update["$set"] = fields
	}
	// A key that is lost in a power failure takes the mails with it.
	users, err := s.usersCollection.Clone(options.Collection().SetWriteConcern(writeconcern.Journaled()))
	if err != nil {
		return err
	}
	result, err := users.UpdateOne(ctx, filter, update)
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return common.ErrUserChanged
	}
	return nil
}

// changeAttempts is how often a change starts again because somebody else changed
// the account at the same time.
const changeAttempts = 5

// changeAccount saves what change returns for the present account: its keys and
// other fields. The same keys and no fields are no change, keys without a mailbox
// are removed. change may take long, because it derives keys from passwords, so
// it runs without s.sealing: new mail would have to wait. saveAccount refuses the
// result if the account isn't the same any more, then change is called again.
func (s *Storage) changeAccount(ctx context.Context, user string, change func(*account) (*accountKeys, bson.M, error)) error {
	for attempt := 1; ; attempt++ {
		a, err := s.account(ctx, user)
		if err != nil {
			return err
		}
		keys, fields, err := change(a)
		if err != nil || keys == a.Keys && len(fields) == 0 {
			return err
		}
		s.sealing.Lock()
		err = s.saveAccount(ctx, a, keys, fields)
		s.sealing.Unlock()
		if !errors.Is(err, common.ErrUserChanged) || attempt == changeAttempts {
			return err
		}
	}
}

// checkPassword returns common.ErrWrongPassword if the password isn't right.
func (a *account) checkPassword(password string) error {
	if bcrypt.CompareHashAndPassword([]byte(a.Password), []byte(password)) != nil {
		return common.ErrWrongPassword
	}
	return nil
}

// currentKey returns nil if new mails of the mailbox are stored readable.
func (s *Storage) currentKey(ctx context.Context, user, email string) (*mailcrypt.MailboxKey, error) {
	a, err := s.account(ctx, user)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	i := a.mailbox(email)
	if i < 0 || !a.Keys.Mailboxes[i].sealsNew() {
		return nil, nil
	}
	return &a.Keys.Mailboxes[i].MailboxKey, nil
}

// DeliveryKey returns the key for new mails, nil if they are stored readable.
func (s *Storage) DeliveryKey(ctx context.Context, email string) (*mailcrypt.MailboxKey, error) {
	user, err := s.userOf(ctx, email)
	if err != nil {
		return nil, err
	}
	return s.currentKey(ctx, user, email)
}

func (s *Storage) userOf(ctx context.Context, email string) (string, error) {
	var result struct{ User string }
	err := s.emailsCollection.FindOne(ctx, bson.M{"email": email}).Decode(&result)
	return result.User, err
}

func sealTexts(key mailcrypt.MailboxKey, id primitive.ObjectID, body *common.MailBody) (*sealedTexts, error) {
	plain, err := bson.Marshal(mailTexts{body.GetPlainText(), body.GetRichText()})
	if err != nil {
		return nil, err
	}
	sealed, err := key.Seal(mailcrypt.TextsOf(id.Hex()), plain)
	return &sealedTexts{Key: key.ID, Texts: sealed}, err
}

func openTexts(key *mailcrypt.PrivateKey, id primitive.ObjectID, sealed *sealedTexts) (texts mailTexts, err error) {
	plain, err := key.Open(mailcrypt.TextsOf(id.Hex()), sealed.Texts)
	if err != nil {
		return texts, err
	}
	return texts, bson.Unmarshal(plain, &texts)
}

// withoutTexts returns a copy, the caller may need the mail again.
func withoutTexts(m *common.Mail) *common.Mail {
	m, _ = proto.Clone(m).(*common.Mail)
	if m.GetBody() != nil {
		m.Body.PlainText, m.Body.RichText = "", ""
	}
	return m
}

// errKeyGone tells that a conversion may have finished since the mail was read.
var errKeyGone = errors.New("the mail needs a key that doesn't exist")

func (s *Storage) privateKey(ctx context.Context, user, email, id string, key *mailcrypt.AccountKey) (*mailcrypt.PrivateKey, error) {
	a, err := s.account(ctx, user)
	if err != nil {
		return nil, err
	}
	i := a.mailbox(email)
	if i < 0 || a.Keys.Mailboxes[i].ID != id {
		return nil, errKeyGone
	}
	if key == nil {
		return nil, common.ErrMailLocked
	}
	private, err := key.OpenMailboxKey(user, email, a.Keys.Mailboxes[i].MailboxKey)
	if errors.Is(err, mailcrypt.ErrLocked) {
		return nil, common.ErrMailLocked
	}
	return private, err
}

// ReadMail returns the mail with its texts. If they are encrypted and key is nil
// or a wrong one, it returns the mail without them and common.ErrMailLocked.
func (s *Storage) ReadMail(user, id string, key *mailcrypt.AccountKey) (*common.MailMetadata, error) {
	m, err := s.readMail(context.Background(), user, id, key)
	if errors.Is(err, errKeyGone) {
		m, err = s.readMail(context.Background(), user, id, key)
	}
	return m, err
}

func (s *Storage) readMail(ctx context.Context, user, id string, key *mailcrypt.AccountKey) (*common.MailMetadata, error) {
	objectID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return nil, err
	}
	found := s.db.Collection(qualifiedMailCollection(user)).FindOne(ctx, bson.M{"_id": objectID})
	m := &common.MailMetadata{Mail: common.NewMail()}
	if err := found.Decode(m); err != nil {
		return nil, err
	}
	var mark struct{ Sealed *sealedTexts }
	if err := found.Decode(&mark); err != nil {
		return nil, err
	}
	if mark.Sealed == nil {
		return m, nil
	}
	private, err := s.privateKey(ctx, user, m.Email, mark.Sealed.Key, key)
	if err != nil {
		return m, err
	}
	texts, err := openTexts(private, objectID, mark.Sealed)
	if err != nil {
		return m, err
	}
	if m.Mail.Body == nil {
		m.Mail.Body = &common.MailBody{}
	}
	m.Mail.Body.PlainText, m.Mail.Body.RichText = texts.Plain, texts.Rich
	return m, nil
}

// Attachment has the readable content, a sealed one only after Load.
type Attachment struct {
	io.ReadSeekCloser
	Modified time.Time
	// Sealed tells that the content is encrypted on the disk.
	Sealed bool

	sealed io.Reader                    // the file until Load
	open   func([]byte) ([]byte, error) // decrypts
}

// sealedFile keeps a caller who forgets Load from sending encrypted data.
type sealedFile struct{ io.Closer }

var errNotLoaded = errors.New("the attachment isn't decrypted yet")

func (sealedFile) Read([]byte) (int, error)       { return 0, errNotLoaded }
func (sealedFile) Seek(int64, int) (int64, error) { return 0, errNotLoaded }

// Load decrypts a sealed attachment. The content is in memory from then on, so
// the caller has to limit how many there are at the same time.
func (a *Attachment) Load() error {
	if a.open == nil {
		return nil
	}
	sealed, err := io.ReadAll(a.sealed)
	if err != nil {
		return err
	}
	content, err := a.open(sealed)
	if err != nil {
		return err
	}
	_ = a.ReadSeekCloser.Close()
	a.ReadSeekCloser, a.sealed, a.open = memoryFile{bytes.NewReader(content)}, nil, nil
	return nil
}

type memoryFile struct{ *bytes.Reader }

func (memoryFile) Close() error { return nil }

// OpenAttachment returns os.ErrNotExist if the user has no such attachment, and
// common.ErrMailLocked if it is encrypted and key is nil or a wrong one.
func (s *Storage) OpenAttachment(user, id string, key *mailcrypt.AccountKey) (*Attachment, error) {
	a, err := s.openAttachment(context.Background(), user, id, key)
	// A conversion may have replaced the file since the mail was read.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errKeyGone) {
		a, err = s.openAttachment(context.Background(), user, id, key)
	}
	return a, err
}

func (s *Storage) openAttachment(ctx context.Context, user, id string, key *mailcrypt.AccountKey) (*Attachment, error) {
	if s.attachmentsPath == "" || id == "" || id != filepath.Base(id) {
		return nil, os.ErrNotExist
	}
	var m struct {
		Email  string
		Sealed *sealedTexts
	}
	err := s.db.Collection(qualifiedMailCollection(user)).FindOne(ctx, bson.M{"mail.body.attachments.id": id},
		options.FindOne().SetProjection(bson.M{"email": 1, "sealed.key": 1})).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}

	var private *mailcrypt.PrivateKey
	if m.Sealed != nil {
		if private, err = s.privateKey(ctx, user, m.Email, m.Sealed.Key, key); err != nil {
			return nil, err
		}
	}
	file, err := os.Open(filepath.Join(s.attachmentsPath, mailcrypt.FileName(id, m.Sealed != nil)))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = os.ErrNotExist
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if m.Sealed == nil {
		return &Attachment{ReadSeekCloser: file, Modified: info.ModTime()}, nil
	}
	return &Attachment{ReadSeekCloser: sealedFile{file}, Modified: info.ModTime(), Sealed: true, sealed: file, open: func(sealed []byte) ([]byte, error) {
		return private.Open(mailcrypt.AttachmentOf(id), sealed)
	}}, nil
}

// OpenKeys returns nil if the user has no encrypted mailbox, and
// common.ErrKeysLocked if the password was changed without the old one.
func (s *Storage) OpenKeys(user, password string) (*mailcrypt.AccountKey, error) {
	a, err := s.account(context.Background(), user)
	if err != nil {
		return nil, err
	}
	return a.open(password)
}

func (a *account) open(password string) (*mailcrypt.AccountKey, error) {
	if a.Keys == nil {
		return nil, nil
	}
	key, err := a.Keys.Password.Open(a.User, password)
	if errors.Is(err, mailcrypt.ErrLocked) {
		return nil, common.ErrKeysLocked
	}
	return key, err
}

// SetEncryption turns the encryption of a mailbox on or off. The existing mails
// follow in the background, see RunConversions. recovery is only returned with
// the first encrypted mailbox of a user, key if there is an unlocked one.
func (s *Storage) SetEncryption(user, password, email string, on bool) (recovery string, key *mailcrypt.AccountKey, err error) {
	emails, err := s.GetEmails(user)
	if err != nil {
		return "", nil, err
	}
	err = s.changeAccount(context.Background(), user, func(a *account) (keys *accountKeys, _ bson.M, err error) {
		keys, recovery, key, err = a.setEncryption(password, email, on, slices.Contains(emails, email), s.encryptionForbidden)
		return keys, nil, err
	})
	if err != nil {
		return "", nil, err
	}
	s.requestConversion(user, key)
	return recovery, key, nil
}

// setEncryption returns the same keys if there is nothing to change.
func (a *account) setEncryption(password, email string, on, known, forbidden bool) (keys *accountKeys, recovery string, key *mailcrypt.AccountKey, err error) {
	if err := a.checkPassword(password); err != nil {
		return nil, "", nil, err
	}
	if !known {
		return nil, "", nil, common.ErrUnknownMailbox
	}
	key, err = a.open(password)
	if errors.Is(err, common.ErrKeysLocked) && !on {
		err = nil // new mails can be readable again without them
	}
	if err != nil {
		return nil, "", nil, err
	}

	i := a.mailbox(email)
	if !on && i < 0 || i >= 0 && on == a.Keys.Mailboxes[i].sealsNew() {
		return a.Keys, "", key, nil
	}
	if on && forbidden {
		return nil, "", nil, common.ErrEncryptionForbidden
	}

	keys = &accountKeys{}
	if a.Keys != nil {
		*keys = *a.Keys
		keys.Mailboxes = slices.Clone(a.Keys.Mailboxes)
	}
	switch {
	case !on:
		keys.Mailboxes[i].State = common.EncryptionOpening
	case i >= 0:
		// The mails that are still encrypted need the same key.
		keys.Mailboxes[i].State = common.EncryptionSealing
	default:
		if a.Keys == nil {
			key, recovery = mailcrypt.NewAccountKey(), mailcrypt.NewRecoveryKey()
			if keys.Password, err = key.LockWithPassword(a.User, password); err != nil {
				return nil, "", nil, err
			}
			if keys.Recovery, err = key.LockWithRecoveryKey(a.User, recovery); err != nil {
				return nil, "", nil, err
			}
		}
		pair, err := key.NewMailboxKey(a.User, email)
		if err != nil {
			return nil, "", nil, err
		}
		keys.Mailboxes = append(keys.Mailboxes, mailboxKey{pair, email, common.EncryptionSealing})
	}
	return keys, recovery, key, nil
}

// NewRecoveryKey replaces the recovery key, the old one is void.
func (s *Storage) NewRecoveryKey(user, password string) (recovery string, err error) {
	err = s.changeAccount(context.Background(), user, func(a *account) (*accountKeys, bson.M, error) {
		if err := a.checkPassword(password); err != nil {
			return nil, nil, err
		}
		key, err := a.open(password)
		if err != nil {
			return nil, nil, err
		}
		if key == nil {
			return nil, nil, common.ErrUnknownMailbox
		}
		recovery = mailcrypt.NewRecoveryKey()
		keys := *a.Keys
		keys.Recovery, err = key.LockWithRecoveryKey(user, recovery)
		return &keys, nil, err
	})
	if err != nil {
		return "", err
	}
	return recovery, nil
}

// RecoverKeys opens the keys with the recovery key and locks them with the
// current password.
func (s *Storage) RecoverKeys(user, password, recovery string) (key *mailcrypt.AccountKey, err error) {
	err = s.changeAccount(context.Background(), user, func(a *account) (*accountKeys, bson.M, error) {
		if err := a.checkPassword(password); err != nil {
			return nil, nil, err
		}
		if a.Keys == nil {
			return nil, nil, common.ErrUnknownMailbox
		}
		var err error
		if key, err = mailcrypt.OpenWithRecoveryKey(user, recovery, a.Keys.Recovery); err != nil {
			return nil, nil, common.ErrWrongRecoveryKey
		}
		keys := *a.Keys
		keys.Password, err = key.LockWithPassword(user, password)
		return &keys, nil, err
	})
	if err != nil {
		return nil, err
	}
	return key, nil
}

// ChangeUser is UpdateUser for somebody who knows the password: the keys of
// encrypted mailboxes are locked with the new one.
func (s *Storage) ChangeUser(user, oldPassword, password, fullName string) error {
	return s.changeAccount(context.Background(), user, func(a *account) (*accountKeys, bson.M, error) {
		if err := a.checkPassword(oldPassword); err != nil {
			return nil, nil, err
		}
		set, err := userFields(password, fullName)
		if err != nil || a.Keys == nil || password == "" {
			return a.Keys, set, err
		}
		keys := *a.Keys
		key, err := a.open(oldPassword)
		if errors.Is(err, common.ErrKeysLocked) { // the recovery key still opens them
			return &keys, set, nil
		}
		if err != nil {
			return nil, nil, err
		}
		keys.Password, err = key.LockWithPassword(user, password)
		return &keys, set, err
	})
}

// Encryption returns the state of all mailboxes of the user.
func (s *Storage) Encryption(user string) ([]common.MailboxEncryption, error) {
	ctx := context.Background()
	a, err := s.account(ctx, user)
	if err != nil {
		return nil, err
	}
	emails, err := s.GetEmails(user)
	if err != nil {
		return nil, err
	}
	mails := s.db.Collection(qualifiedMailCollection(user))
	var result []common.MailboxEncryption
	for _, email := range emails {
		total, err := mails.CountDocuments(ctx, bson.M{"email": email})
		if err != nil {
			return nil, err
		}
		state := common.MailboxEncryption{Email: email, State: common.EncryptionOff, Total: int(total)}
		if i := a.mailbox(email); i >= 0 {
			state.State = a.Keys.Mailboxes[i].State
			sealed, err := mails.CountDocuments(ctx, sealedFilter(email))
			if err != nil {
				return nil, err
			}
			switch state.State {
			case common.EncryptionSealing:
				state.Remaining = max(0, int(total-sealed))
			case common.EncryptionOpening:
				state.Remaining = int(sealed)
			}
			state.Failed, state.Waiting = s.conversions.status(email)
		}
		result = append(result, state)
	}
	return result, nil
}
