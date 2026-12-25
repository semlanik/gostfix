package db

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"
	"gostfix/utils"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"
	"go.mongodb.org/mongo-driver/x/mongo/driver/topology"
)

// conversions are the users whose existing mails have to be encrypted or
// decrypted.
type conversions struct {
	mu      sync.Mutex
	waiting map[string]*mailcrypt.AccountKey // by user, nil: the keys are locked
	order   []string
	wake    chan struct{}
	results map[string]conversionResult // by mailbox, of the last run
	keyed   map[string]bool             // users whose last request had the key
	pause   time.Duration               // after an error of the database, 0 is conversionPause
}

const conversionPause = 30 * time.Second

// later calls again after an error of the database, unless ctx is done.
func (c *conversions) later(ctx context.Context, again func()) {
	pause := c.pause
	if pause == 0 {
		pause = conversionPause
	}
	go func() {
		select {
		case <-time.After(pause):
			again()
		case <-ctx.Done():
		}
	}()
}

type conversionResult struct {
	user   string
	failed int
	locked bool
}

func (c *conversions) wakeup() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}

func (c *conversions) next() (user string, key *mailcrypt.AccountKey, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.order) == 0 {
		return "", nil, false
	}
	user, c.order = c.order[0], c.order[1:]
	key = c.waiting[user]
	delete(c.waiting, user)
	for email, r := range c.results {
		if r.user == user {
			delete(c.results, email)
		}
	}
	return user, key, true
}

// status doesn't tell what another run is going to try again: the settings page
// would stop to wait for it.
func (c *conversions) status(email string) (failed int, locked bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.results[email]
	if key, queued := c.waiting[r.user]; queued {
		return 0, r.locked && key == nil
	}
	return r.failed, r.locked
}

func (c *conversions) finished(email string, r conversionResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.results == nil {
		c.results = map[string]conversionResult{}
	}
	c.results[email] = r
}

// requestConversion never blocks. key may be nil.
func (s *Storage) requestConversion(user string, key *mailcrypt.AccountKey) {
	c := &s.conversions
	wake := c.wakeup()
	c.mu.Lock()
	if c.waiting == nil {
		c.waiting = map[string]*mailcrypt.AccountKey{}
	}
	waiting, queued := c.waiting[user]
	if !queued {
		c.order = append(c.order, user)
	}
	if key != nil || waiting == nil {
		c.waiting[user] = key
	}
	if c.keyed == nil {
		c.keyed = map[string]bool{}
	}
	c.keyed[user] = key != nil
	c.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// retryConversion requests nothing without the key if a run with it was requested
// meanwhile: that one does more, and its result would get lost.
func (s *Storage) retryConversion(user string, key *mailcrypt.AccountKey) {
	c := &s.conversions
	c.mu.Lock()
	keyed := c.keyed[user]
	c.mu.Unlock()
	if key != nil || !keyed {
		s.requestConversion(user, key)
	}
}

// ResumeConversions continues what needs the keys of the user.
func (s *Storage) ResumeConversions(user string, key *mailcrypt.AccountKey) {
	if key != nil {
		s.requestConversion(user, key)
	}
}

// RunConversions encrypts and decrypts existing mails until ctx is done, one
// mailbox after the other. It may be interrupted at any time.
func (s *Storage) RunConversions(ctx context.Context) {
	wake := s.conversions.wakeup()
	s.requestUnfinished(ctx)
	for ctx.Err() == nil {
		user, key, ok := s.conversions.next()
		if !ok {
			select {
			case <-wake:
			case <-ctx.Done():
			}
			continue
		}
		if err := s.convertUser(ctx, user, key); err != nil && ctx.Err() == nil {
			log.Printf("The encryption of %s couldn't be changed: %v", qualifiedMailCollection(user), err)
		}
	}
}

func (s *Storage) requestUnfinished(ctx context.Context) {
	users, err := s.unfinishedUsers(ctx)
	if err != nil && ctx.Err() == nil {
		log.Printf("Unable to look for unfinished encryptions: %v", err)
		s.conversions.later(ctx, func() { s.requestUnfinished(ctx) })
	}
	for _, user := range users {
		s.retryConversion(user, nil)
	}
}

func (s *Storage) unfinishedUsers(ctx context.Context) ([]string, error) {
	cur, err := s.usersCollection.Find(ctx,
		bson.M{"keys.mailboxes.state": bson.M{"$in": bson.A{common.EncryptionSealing, common.EncryptionOpening}}},
		options.Find().SetProjection(bson.M{"user": 1}))
	if err != nil {
		return nil, err
	}
	var users []struct{ User string }
	if err := cur.All(ctx, &users); err != nil {
		return nil, err
	}
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.User
	}
	return names, nil
}

var (
	// errSwitched tells that the user changed the direction during a run.
	errSwitched = errors.New("the encryption was switched")
	// errMailsLeft tells that a run didn't change all mails, another one wouldn't
	// do it either.
	errMailsLeft = errors.New("some mails are left")
)

// unavailable tells that the database didn't answer, or that it is stopping or
// changing its primary. Everything may work again in a moment.
func unavailable(err error) bool {
	var selection topology.ServerSelectionError
	if mongo.IsNetworkError(err) || mongo.IsTimeout(err) || errors.As(err, &selection) || errors.Is(err, mongo.ErrClientDisconnected) {
		return true
	}
	var server mongo.ServerError
	if !errors.As(err, &server) {
		return false
	}
	return server.HasErrorLabel("RetryableWriteError") || slices.ContainsFunc(stateChanges, server.HasErrorCode)
}

// stateChanges are the codes that the drivers call "state change errors".
var stateChanges = []int{91, 189, 10107, 11600, 11602, 13435, 13436}

func (s *Storage) convertUser(ctx context.Context, user string, key *mailcrypt.AccountKey) error {
	a, err := s.account(ctx, user)
	if errors.Is(err, mongo.ErrNoDocuments) { // removed
		return nil
	}
	if err != nil {
		s.conversions.later(ctx, func() { s.retryConversion(user, key) })
		return err
	}
	if a.Keys == nil {
		return nil
	}
	var errs []error
	again := false
	for _, m := range a.Keys.Mailboxes {
		if m.State != common.EncryptionSealing && m.State != common.EncryptionOpening {
			continue
		}
		c := conversion{s: s, user: user, mailbox: m, mails: s.db.Collection(qualifiedMailCollection(user),
			options.Collection().SetWriteConcern(writeconcern.Journaled()))}
		result, err := c.run(ctx, key)
		if errors.Is(err, errSwitched) {
			// The switch requests another run.
			continue
		}
		if errors.Is(err, common.ErrUserChanged) {
			s.requestConversion(user, key)
			continue
		}
		if err != nil {
			errs = append(errs, err)
		}
		if err != nil && !errors.Is(err, errMailsLeft) {
			// Of the database. Without a result the settings show that it goes on.
			again = true
			if unavailable(err) {
				break // for the other mailboxes, too
			}
			continue
		}
		if err != nil {
			result.failed = max(result.failed, 1)
		}
		if ctx.Err() == nil {
			result.user = user
			s.conversions.finished(m.Email, result)
		}
	}
	if again {
		s.conversions.later(ctx, func() { s.retryConversion(user, key) })
	}
	return errors.Join(errs...)
}

func sealedFilter(email string) bson.M {
	return bson.M{"email": email, "sealed.key": bson.M{"$gt": ""}}
}

func readableFilter(email string) bson.M {
	return bson.M{"email": email, "sealed.key": nil}
}

// conversion changes the mails of one mailbox in one direction.
type conversion struct {
	s       *Storage
	user    string
	mailbox mailboxKey // as it was at the beginning
	mails   *mongo.Collection
	private *mailcrypt.PrivateKey // only to decrypt
}

type convertedMail struct {
	ID     primitive.ObjectID `bson:"_id"`
	Mail   *common.Mail
	Sealed *sealedTexts
}

func (c *conversion) seals() bool { return c.mailbox.State == common.EncryptionSealing }

// check returns errSwitched if the user wants something else meanwhile.
func (c *conversion) check(ctx context.Context) (*account, error) {
	a, err := c.s.account(ctx, c.user)
	if err != nil {
		return nil, err
	}
	i := a.mailbox(c.mailbox.Email)
	if i < 0 || a.Keys.Mailboxes[i].ID != c.mailbox.ID || a.Keys.Mailboxes[i].State != c.mailbox.State {
		return nil, errSwitched
	}
	return a, nil
}

func (c *conversion) run(ctx context.Context, key *mailcrypt.AccountKey) (result conversionResult, err error) {
	// Only with this one key the index has the mails in the order of _id. Mails
	// with another one can't be opened, finish finds them.
	todo, done := readableFilter(c.mailbox.Email), bson.M{"email": c.mailbox.Email, "sealed.key": c.mailbox.ID}
	if !c.seals() {
		todo, done = done, todo
		left, err := c.mails.CountDocuments(ctx, sealedFilter(c.mailbox.Email))
		if err != nil {
			return result, err
		}
		if left > 0 {
			if key != nil {
				c.private, err = key.OpenMailboxKey(c.user, c.mailbox.Email, c.mailbox.MailboxKey)
			}
			if key == nil || errors.Is(err, mailcrypt.ErrLocked) {
				result.locked = true
				return result, nil
			}
			if err != nil { // damaged
				return result, fmt.Errorf("%w: %w", errMailsLeft, err)
			}
		}
	}
	// A run that was interrupted may have left the old files of the last mail.
	done["mail.body.attachments.0"] = bson.M{"$exists": true}
	for _, step := range []struct {
		filter bson.M
		fields bson.M // nil: all
		do     func(context.Context, *convertedMail) error
	}{{done, bson.M{"mail.body.attachments.id": 1}, c.removeOldFiles}, {todo, nil, c.convert}} {
		failed, err := c.each(ctx, step.filter, step.fields, step.do)
		result.failed += failed
		if err != nil {
			return result, err
		}
	}
	return result, c.finish(ctx, result.failed)
}

// each calls do for all mails once, a failing one doesn't stop the others.
func (c *conversion) each(ctx context.Context, filter, fields bson.M, do func(context.Context, *convertedMail) error) (failed int, err error) {
	for {
		if _, err := c.check(ctx); err != nil {
			return failed, err
		}
		var m convertedMail
		err := c.mails.FindOne(ctx, filter, options.FindOne().SetSort(bson.M{"_id": 1}).SetProjection(fields)).Decode(&m)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return failed, nil
		}
		if err != nil {
			return failed, err
		}
		filter["_id"] = bson.M{"$gt": m.ID}
		if err := do(ctx, &m); err != nil {
			if ctx.Err() != nil {
				return failed, ctx.Err()
			}
			if unavailable(err) {
				return failed, err
			}
			// Only the id: everything else is private.
			log.Printf("The encryption of the mail %s couldn't be changed: %v", m.ID.Hex(), err)
			failed++
		}
	}
}

func (c *conversion) path(id string, sealed bool) string {
	return filepath.Join(c.s.attachmentsPath, mailcrypt.FileName(filepath.Base(id), sealed))
}

func (c *conversion) attachments(m *convertedMail) []*common.AttachmentHeader {
	if c.s.attachmentsPath == "" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(m.Mail.GetBody().GetAttachments()), func(a *common.AttachmentHeader) bool {
		return a.Id == "" || a.Id != filepath.Base(a.Id) // no file belongs to it
	})
}

// removeOldFiles is for a mail that is converted already.
func (c *conversion) removeOldFiles(_ context.Context, m *convertedMail) error {
	var errs []error
	for _, a := range c.attachments(m) {
		old := c.path(a.Id, !c.seals())
		if !utils.FileExists(old) {
			continue
		}
		if !utils.FileExists(c.path(a.Id, c.seals())) {
			errs = append(errs, fmt.Errorf("only the old file of the attachment %s exists", a.Id))
			continue
		}
		errs = append(errs, os.Remove(old))
	}
	return errors.Join(errs...)
}

// convert writes the new files, changes the mail with a single update and
// removes the old files. After each step the mail is complete.
func (c *conversion) convert(ctx context.Context, m *convertedMail) error {
	texts, update, err := c.texts(m)
	if err != nil {
		return err
	}
	if m.Mail.GetBody() != nil {
		update["$set"].(bson.M)["mail.body.plaintext"] = texts.Plain
		update["$set"].(bson.M)["mail.body.richtext"] = texts.Rich
	} else if !c.seals() && texts != (mailTexts{}) {
		return errors.New("the mail has no body")
	}
	if len(update["$set"].(bson.M)) == 0 {
		delete(update, "$set")
	}

	written, err := c.writeNewFiles(m)
	if err != nil {
		removeFiles(written)
		return err
	}
	filter := bson.M{"_id": m.ID, "sealed.key": nil}
	if m.Sealed != nil {
		filter["sealed.key"] = m.Sealed.Key
	}
	result, err := c.mails.UpdateOne(ctx, filter, update)
	if err != nil {
		// The update may have happened, so both files stay. The next run knows.
		return err
	}
	if result.MatchedCount == 0 { // deleted meanwhile
		removeFiles(written)
		return nil
	}
	return c.removeOldFiles(ctx, m)
}

// texts returns the readable part of the body and the other changes.
func (c *conversion) texts(m *convertedMail) (mailTexts, bson.M, error) {
	if c.seals() {
		sealed, err := sealTexts(c.mailbox.MailboxKey, m.ID, m.Mail.GetBody())
		return mailTexts{}, bson.M{"$set": bson.M{"sealed": sealed}}, err
	}
	if m.Sealed.Key != c.mailbox.ID {
		return mailTexts{}, nil, errKeyGone
	}
	texts, err := openTexts(c.private, m.ID, m.Sealed)
	return texts, bson.M{"$unset": bson.M{"sealed": 1}, "$set": bson.M{}}, err
}

func (c *conversion) writeNewFiles(m *convertedMail) (written []string, err error) {
	for _, a := range c.attachments(m) {
		content, err := os.ReadFile(c.path(a.Id, !c.seals()))
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("The attachment %s of the mail %s is missing", a.Id, m.ID.Hex())
			continue
		}
		if err != nil {
			return written, err
		}
		if c.seals() {
			content, err = c.mailbox.Seal(mailcrypt.AttachmentOf(a.Id), content)
		} else {
			content, err = c.private.Open(mailcrypt.AttachmentOf(a.Id), content)
		}
		if err != nil {
			return written, fmt.Errorf("attachment %s: %w", a.Id, err)
		}
		path := c.path(a.Id, c.seals())
		written = append(written, path)
		if err := utils.WriteDurable(path, content); err != nil {
			return written, err
		}
	}
	if len(written) == 0 {
		return nil, nil
	}
	return written, utils.SyncDirectory(c.s.attachmentsPath)
}

func removeFiles(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}

// finish ends the conversion if nothing is left. New mails can't be stored
// meanwhile.
func (c *conversion) finish(ctx context.Context, failed int) error {
	c.s.sealing.Lock()
	defer c.s.sealing.Unlock()
	a, err := c.check(ctx)
	if err != nil {
		return err
	}
	left := readableFilter(c.mailbox.Email)
	if !c.seals() {
		left = sealedFilter(c.mailbox.Email)
	}
	count, err := c.mails.CountDocuments(ctx, left)
	if err != nil {
		return err
	}
	if failed > 0 {
		return nil
	}
	if count > 0 {
		return fmt.Errorf("%w: %d", errMailsLeft, count)
	}
	if !c.seals() {
		return c.s.saveAccount(ctx, a, a.without(c.mailbox.Email), nil)
	}
	keys := *a.Keys
	keys.Mailboxes = slices.Clone(keys.Mailboxes)
	keys.Mailboxes[a.mailbox(c.mailbox.Email)].State = common.EncryptionOn
	return c.s.saveAccount(ctx, a, &keys, nil)
}

// without returns the keys without the ones of a mailbox. If it was the last one
// saveAccount removes the others, too.
func (a *account) without(email string) *accountKeys {
	keys := *a.Keys
	keys.Mailboxes = slices.DeleteFunc(slices.Clone(keys.Mailboxes), func(m mailboxKey) bool { return m.Email == email })
	return &keys
}

// removeKey forgets the key pair of a mailbox whose mails are deleted. The
// server may change the account at the same time.
func (s *Storage) removeKey(ctx context.Context, user, email string) error {
	err := s.changeAccount(ctx, user, func(a *account) (*accountKeys, bson.M, error) {
		if a.mailbox(email) < 0 {
			return a.Keys, nil, nil
		}
		return a.without(email), nil, nil
	})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	return err
}
