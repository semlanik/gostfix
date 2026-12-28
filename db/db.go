/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package db

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"gostfix/common"
	"gostfix/config"
	"gostfix/mailcrypt"
	"gostfix/utils"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/protobuf/proto"
)

// StorageOption configures optional integrations on Storage.
type StorageOption func(*Storage)

// WithVMailbox attaches a VMailboxUtil (e.g. LMDB map) so email mutations and ReadEmailMaps stay in sync.
func WithVMailbox(vm vmailbox.VMailboxUtil) StorageOption {
	return func(s *Storage) {
		s.vmailbox = vm
	}
}

// WithVMailboxBase configures the directory where virtual mailbox spool files live.
func WithVMailboxBase(base string) StorageOption {
	return func(s *Storage) {
		s.vmailboxBase = base
	}
}

// WithAttachmentsPath configures the directory where mail attachments are stored on disk.
func WithAttachmentsPath(path string) StorageOption {
	return func(s *Storage) {
		s.attachmentsPath = path
	}
}

// WithSingleMailbox restricts every account to its main email.
func WithSingleMailbox(single bool) StorageOption {
	return func(s *Storage) {
		s.singleMailbox = single
	}
}

var (
	ErrUserExists    = errors.New("user exists")
	ErrEmailExists   = errors.New("email exists")
	ErrSingleMailbox = errors.New("only one mailbox per account is allowed by the configuration")
)

type Storage struct {
	db                  *mongo.Database
	usersCollection     *mongo.Collection
	tokensCollection    *mongo.Collection
	emailsCollection    *mongo.Collection
	allEmailsCollection *mongo.Collection

	vmailbox        vmailbox.VMailboxUtil
	vmailboxBase    string
	attachmentsPath string
	singleMailbox   bool

	encryptionForbidden bool
	// sealing keeps the encryption of a mailbox as it is while a new mail is
	// stored: whoever changes keys or states holds it for writing.
	sealing     sync.RWMutex
	conversions conversions

	notifiers     []common.Notifier
	notifiersLock sync.Mutex
}

func qualifiedMailCollection(user string) string {
	sum := sha1.Sum([]byte(user))
	return "mb" + hex.EncodeToString(sum[:])
}

// operationTimeout ends every operation that has no deadline of its own: a
// database that doesn't answer must not stop the delivery of mail for ever.
const operationTimeout = time.Minute

// wholeMailboxTimeout is for operations that look at all mails of a mailbox.
const wholeMailboxTimeout = 10 * time.Minute

func clientOptions(cfg config.DatabaseConfig) *options.ClientOptions {
	return options.Client().SetTimeout(operationTimeout).ApplyURI(cfg.GetURI())
}

// Connect returns the database of gostfix without reading or changing it.
func Connect(cfg config.DatabaseConfig) (*mongo.Database, error) {
	client, err := mongo.Connect(clientOptions(cfg))
	if err != nil {
		return nil, err
	}

	return client.Database("gostfix"), nil
}

func NewStorage(cfg config.DatabaseConfig, opts ...StorageOption) (*Storage, error) {
	database, err := Connect(cfg)
	if err != nil {
		return nil, err
	}
	return NewStorageFromDatabase(database, opts...)
}

// NewStorageFromDatabase initializes Storage on an already-connected mongo.Database.
func NewStorageFromDatabase(database *mongo.Database, opts ...StorageOption) (*Storage, error) {
	s := NewStorageForTesting(database, opts...)
	// Before anything is created: data of another format must stay as it is. New
	// data gets its mark here, without it the next start would take it for old.
	if err := InitFormat(context.Background(), s.data()); err != nil {
		return nil, err
	}

	collections, err := database.ListCollectionNames(context.Background(), bson.D{})
	if err != nil {
		return nil, err
	}

	if !slices.Contains(collections, "allEmails") {
		unwindStage := bson.D{{Key: "$unwind", Value: bson.D{{Key: "path", Value: "$email"}}}}
		groupStage := bson.D{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "null"},
			{Key: "emails", Value: bson.D{{Key: "$addToSet", Value: "$email"}}},
		}}}
		pipeline := mongo.Pipeline{unwindStage, groupStage}
		if err := database.CreateView(context.Background(), "allEmails", "emails", pipeline); err != nil {
			return nil, err
		}
	}

	s.ensureUnique(context.Background())
	return s, nil
}

// NewStorageForTesting constructs a Storage handle without running collection/index DDL.
func NewStorageForTesting(database *mongo.Database, opts ...StorageOption) *Storage {
	s := &Storage{
		db:                  database,
		usersCollection:     database.Collection("users"),
		tokensCollection:    database.Collection("tokens"),
		emailsCollection:    database.Collection("emails"),
		allEmailsCollection: database.Collection("allEmails"),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func (s *Storage) AddUser(user, password, fullName string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	userInfo := bson.M{
		"user":     user,
		"password": string(hash),
		"fullName": fullName,
	}
	if _, err = s.usersCollection.InsertOne(context.Background(), userInfo); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return ErrUserExists
		}
		return err
	}

	// Of an earlier user with this name.
	if _, err = s.tokensCollection.DeleteOne(context.Background(), bson.M{"user": user}); err == nil {
		err = s.addEmail(user, user, true)
	}
	if err != nil {
		_, _ = s.usersCollection.DeleteOne(context.Background(), bson.M{"user": user})
		return err
	}

	// The user works without the index, and the next start creates it.
	if err = s.ensureMailIndexes(context.Background(), qualifiedMailCollection(user)); err != nil {
		log.Printf("The mail list of a new user will be slow: %v", err)
	}

	return nil
}

func (s *Storage) RemoveUser(user string) error {
	userFilter := bson.M{"user": user}
	emails, err := s.GetEmails(user)
	if err != nil {
		return err
	}

	if err := s.RemoveEmails(user, emails); err != nil {
		return err
	}

	if _, err := s.emailsCollection.DeleteOne(context.Background(), userFilter); err != nil {
		return err
	}

	if _, err := s.usersCollection.DeleteOne(context.Background(), userFilter); err != nil {
		return err
	}
	// Last: until the user is gone a login may add one.
	_, err = s.tokensCollection.DeleteOne(context.Background(), userFilter)
	return err
}

// userFields returns what a change of a user sets. Invalid names are ignored.
func userFields(password, fullName string) (bson.M, error) {
	fields := bson.M{}
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		fields["password"] = string(hash)
	}
	if len(fullName) > 0 && len(fullName) < 128 && utils.RegExpUtilsInstance().FullNameChecker.MatchString(fullName) {
		fields["fullName"] = fullName
	}
	return fields, nil
}

// UpdateUser returns common.ErrKeysLocked if the user has encrypted mails and
// the password is another one: it can't open them, see ChangeUser.
func (s *Storage) UpdateUser(user, password, fullName string) error {
	return s.updateUser(user, password, fullName, false)
}

// ForceUpdateUser is UpdateUser that sets the password anyway. The user needs
// the recovery key to read encrypted mails.
func (s *Storage) ForceUpdateUser(user, password, fullName string) error {
	return s.updateUser(user, password, fullName, true)
}

func (s *Storage) updateUser(user, password, fullName string, force bool) error {
	changed := false
	err := s.changeAccount(context.Background(), user, func(a *account) (*accountKeys, bson.M, error) {
		password := password // another attempt has to compare it again
		if a.Keys != nil && password != "" {
			if bcrypt.CompareHashAndPassword([]byte(a.Password), []byte(password)) == nil {
				password = ""
			} else if !force {
				return nil, nil, common.ErrKeysLocked
			}
		}
		fields, err := userFields(password, fullName)
		changed = fields["password"] != nil
		return a.Keys, fields, err
	})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil || !changed {
		return err
	}
	// Whoever is signed in with the old password has to sign in again.
	_, err = s.tokensCollection.DeleteOne(context.Background(), bson.M{"user": user})
	return err
}

func (s *Storage) AddEmail(user string, email string) error {
	if s.singleMailbox {
		return ErrSingleMailbox
	}
	return s.addEmail(user, email, false)
}

func (s *Storage) addEmail(user string, email string, upsert bool) error {
	result := struct {
		User string
	}{}
	if err := s.usersCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(&result); err != nil {
		return err
	}

	emails, err := s.GetAllEmails()
	if err != nil {
		return err
	}

	if slices.Contains(emails, email) {
		return ErrEmailExists
	}

	if !utils.ValidMailbox(email) {
		return errors.New("invalid email format")
	}

	_, err = s.emailsCollection.UpdateOne(context.Background(),
		bson.M{"user": user},
		bson.M{"$addToSet": bson.M{"email": email}},
		options.UpdateOne().SetUpsert(upsert))
	if mongo.IsDuplicateKeyError(err) {
		return ErrEmailExists
	}
	if err != nil {
		return err
	}

	// After the database: before it the address may still become the one of
	// somebody else, whose entry must not be changed.
	if s.vmailbox != nil {
		if err := s.vmailbox.Add(email, user); err != nil {
			_, undo := s.emailsCollection.UpdateOne(context.Background(), bson.M{"user": user}, bson.M{"$pull": bson.M{"email": email}})
			return errors.Join(fmt.Errorf("unable to add email to virtual mailbox map: %w", err), undo)
		}
	}
	return nil
}

func (s *Storage) RemoveEmails(user string, emails []string) error {
	for _, email := range emails {
		attachments, err := s.attachmentIDs(user, email)
		if err != nil {
			return err
		}

		if res := s.emailsCollection.FindOne(context.Background(),
			bson.M{"user": user, "email": email}); res.Err() != nil {
			return fmt.Errorf("email %s doesn't belong to user %s", email, user)
		}

		if s.vmailbox != nil {
			if err := s.vmailbox.Remove(email); err != nil {
				log.Printf("Unable to remove email %s from virtual mailbox map: %v", email, err)
			}
		}

		if err := s.deleteMails(user, email); err != nil {
			return err
		}
		// After the mails, see DeleteMail.
		for _, id := range attachments {
			_ = s.removeAttachment(id)
		}

		// Before the address: without it the command can't be repeated.
		if err := s.removeKey(context.Background(), user, email); err != nil {
			return err
		}
		if _, err := s.emailsCollection.UpdateOne(context.Background(),
			bson.M{"user": user},
			bson.M{"$pull": bson.M{"email": email}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Storage) deleteMails(user, email string) error {
	ctx, cancel := context.WithTimeout(context.Background(), wholeMailboxTimeout)
	defer cancel()
	_, err := s.db.Collection(qualifiedMailCollection(user)).DeleteMany(ctx, bson.M{"email": email})
	return err
}

func (s *Storage) RemoveEmail(user string, email string) error {
	if user == email {
		return fmt.Errorf("can't remove email %s, since it's the user's main email", email)
	}
	return s.RemoveEmails(user, []string{email})
}

func (s *Storage) SaveMail(email, folder string, m *common.Mail, read bool) error {
	return s.insertMail(context.Background(), bson.NewObjectID(), email, folder, m, read, nil)
}

// insertMail stores the mail and notifies the listeners. The texts are encrypted
// if the mailbox is. usable may refuse the key that the mailbox has now.
func (s *Storage) insertMail(ctx context.Context, id bson.ObjectID, email, folder string, m *common.Mail, read bool,
	usable func(*mailcrypt.MailboxKey) bool, opts ...options.Lister[options.CollectionOptions]) error {
	user, err := s.userOf(ctx, email)
	if err != nil {
		return err
	}

	s.sealing.RLock()
	m, err = s.insertSealed(ctx, id, user, email, folder, m, read, usable, opts...)
	s.sealing.RUnlock()
	if err != nil {
		return err
	}

	var mailCopy *common.Mail
	if m != nil {
		mailCopy, _ = proto.Clone(m).(*common.Mail)
	}
	s.notifyNewMail(email, common.MailMetadata{
		Id:     id.Hex(),
		Email:  email,
		Read:   read,
		Trash:  false,
		Folder: folder,
		User:   user,
		Mail:   mailCopy,
	})

	stats, err := s.emailStats(ctx, user, email, folder)
	if err == nil {
		s.notifyMailboxUpdate(email, []*common.FolderStat{stats})
	}

	return nil
}

// insertSealed needs s.sealing. It returns the mail as everybody may see it.
func (s *Storage) insertSealed(ctx context.Context, id bson.ObjectID, user, email, folder string, m *common.Mail, read bool,
	usable func(*mailcrypt.MailboxKey) bool, opts ...options.Lister[options.CollectionOptions]) (*common.Mail, error) {
	key, err := s.currentKey(ctx, user, email)
	if err != nil {
		return nil, err
	}
	if usable != nil && !usable(key) {
		return nil, common.ErrKeyChanged
	}
	var sealed *sealedTexts
	if key != nil && m != nil {
		if sealed, err = sealTexts(*key, id, m.Body); err != nil {
			return nil, err
		}
		m = withoutTexts(m)
	}

	_, err = s.db.Collection(qualifiedMailCollection(user), opts...).InsertOne(ctx, &struct {
		ID     bson.ObjectID `bson:"_id"`
		Email  string
		Mail   *common.Mail
		Folder string
		Read   bool
		Trash  bool
		Sealed *sealedTexts `bson:",omitempty"`
	}{
		ID:     id,
		Email:  email,
		Mail:   m,
		Folder: folder,
		Read:   read,
		Trash:  false,
		Sealed: sealed,
	}, options.InsertOne().SetBypassDocumentValidation(true))
	return m, err
}

// mailID gives the same error for an id that can't exist as for a mail that doesn't.
func mailID(id string) (bson.ObjectID, error) {
	oId, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return oId, common.ErrMailNotFound
	}
	return oId, nil
}

func missing(err error) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return common.ErrMailNotFound
	}
	return err
}

// DeleteMail deletes a mail only if it is in the trash, else it returns
// common.ErrMailNotInTrash: a page may not know yet that it was restored.
func (s *Storage) DeleteMail(user string, mailId string) error {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	oId, err := mailID(mailId)
	if err != nil {
		return err
	}

	filter := folderFilter("", common.Trash)
	delete(filter, "email") // of any mailbox of the user
	filter["_id"] = oId
	// First the mail: a conversion that runs meanwhile then removes its files.
	result, err := decodeMail(mailsCollection.FindOneAndDelete(context.Background(), filter))
	if errors.Is(err, mongo.ErrNoDocuments) {
		if n, errCount := mailsCollection.CountDocuments(context.Background(), bson.M{"_id": oId}); errCount != nil {
			return errCount
		} else if n > 0 {
			return common.ErrMailNotInTrash
		}
	}
	if err != nil {
		return missing(err)
	}

	if result.Mail != nil && result.Mail.Body != nil {
		for _, attachment := range result.Mail.Body.Attachments {
			_ = s.removeAttachment(attachment.Id)
		}
	}

	stats, errTemp := s.GetEmailStats(user, result.Email, common.Trash)
	if errTemp == nil {
		s.notifyMailboxUpdate(result.Email, []*common.FolderStat{stats})
	}

	return nil
}

// folderFilter selects the mails of a folder. MongoDB has to be able to decide it
// with mailIndex alone: with $exists it may read every mail of the folder.
func folderFilter(email, folder string) bson.M {
	if folder == common.Trash {
		return bson.M{"email": email, "$or": bson.A{
			bson.M{"trash": true},
			bson.M{"folder": folder}, // Legacy for old databases
		}}
	}
	// Mails of old databases have no trash.
	return bson.M{"email": email, "folder": folder, "trash": bson.M{"$ne": true}}
}

// decodeMail reads a mail from the result of any query. The driver refuses to read
// an ObjectID into the string of common.MailMetadata, and its option for that
// doesn't work with Aggregate.
func decodeMail(from interface{ Decode(any) error }) (*common.MailMetadata, error) {
	m := struct {
		ID     bson.ObjectID `bson:"_id"`
		Email  string
		User   string
		Mail   *common.Mail
		Read   bool
		Folder string
		Trash  bool
	}{Mail: common.NewMail()}
	if err := from.Decode(&m); err != nil {
		return nil, err
	}
	return &common.MailMetadata{Id: m.ID.Hex(), Email: m.Email, User: m.User, Mail: m.Mail, Read: m.Read, Folder: m.Folder, Trash: m.Trash}, nil
}

func (s *Storage) GetMailList(user, email, folder string, frame *common.Frame) ([]*common.MailMetadata, error) {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	matchFilter := folderFilter(email, folder)
	request := bson.A{
		bson.M{"$match": matchFilter},
		bson.M{"$sort": bson.M{"mail.header.date": -1}},
	}

	if frame != nil && frame.Skip > 0 {
		request = append(request, bson.M{"$skip": frame.Skip})
	}

	if frame != nil && frame.Limit > 0 {
		request = append(request, bson.M{"$limit": frame.Limit})
	}

	// The list doesn't show the texts, but they are nearly all of the data.
	request = append(request, bson.M{"$project": bson.D{{Key: "mail.body.plaintext", Value: 0}, {Key: "mail.body.richtext", Value: 0}, {Key: "sealed", Value: 0}}})

	cur, err := mailsCollection.Aggregate(context.Background(), request)
	if err != nil {
		log.Println(err.Error())
		return nil, err
	}
	defer cur.Close(context.Background())

	var headers []*common.MailMetadata
	for cur.Next(context.Background()) {
		result, err := decodeMail(cur)
		if err != nil {
			log.Printf("Unable to read database mail record: %s", err)
			continue
		}
		headers = append(headers, result)
	}

	return headers, nil
}

func (s *Storage) GetUserInfo(user string) (*common.UserInfo, error) {
	result := &common.UserInfo{}
	err := s.usersCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(result)
	return result, err
}

func (s *Storage) GetEmailStats(user string, email string, folder string) (*common.FolderStat, error) {
	return s.emailStats(context.Background(), user, email, folder)
}

func (s *Storage) emailStats(ctx context.Context, user, email, folder string) (*common.FolderStat, error) {
	stat := &common.FolderStat{
		Folder: folder,
	}

	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	matchFilter := folderFilter(email, folder)
	cur, err := mailsCollection.Aggregate(ctx, bson.A{bson.M{"$match": matchFilter}, bson.M{"$count": "total"}})
	if err != nil {
		return stat, err
	}
	if cur.Next(ctx) {
		_ = cur.Decode(stat)
	}
	_ = cur.Close(ctx)

	matchFilter["read"] = false

	cur, err = mailsCollection.Aggregate(ctx, bson.A{bson.M{"$match": matchFilter}, bson.M{"$count": "unread"}})
	if err != nil {
		return stat, err
	}
	if cur.Next(ctx) {
		_ = cur.Decode(stat)
	}
	_ = cur.Close(ctx)

	return stat, nil
}

func (s *Storage) GetMail(user string, id string) (*common.MailMetadata, error) {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	oId, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return nil, err
	}

	return decodeMail(mailsCollection.FindOne(context.Background(), bson.M{"_id": oId}))
}

func (s *Storage) SetRead(user string, id string, read bool) error {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	oId, err := mailID(id)
	if err != nil {
		return err
	}
	result, err := mailsCollection.UpdateOne(context.Background(), bson.M{"_id": oId}, bson.M{"$set": bson.M{"read": read}})
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return common.ErrMailNotFound
	}

	s.notifyMailboxUpdateForMail(user, id)

	return nil
}

func (s *Storage) UpdateMail(user string, id string, mailMap any) error {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	oId, err := mailID(id)
	if err != nil {
		return err
	}

	update, err := moveUpdate(mailMap)
	if err != nil {
		return err
	}

	fromFolder := ""
	metadata, err := s.GetMail(user, id)
	if err == nil {
		if metadata.Trash {
			fromFolder = common.Trash
		} else {
			fromFolder = metadata.Folder
		}
	} else {
		log.Printf("Unable to get mail info to update folder statistics %s", err)
	}

	result, err := mailsCollection.UpdateOne(context.Background(), bson.M{"_id": oId}, update)
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return common.ErrMailNotFound
	}

	s.notifyMailboxUpdateForMail(user, id, fromFolder)

	return nil
}

func (s *Storage) GetUsers() ([]string, error) {
	return s.getUsers(context.Background())
}

func (s *Storage) getUsers(ctx context.Context) ([]string, error) {
	cur, err := s.usersCollection.Find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	defer cur.Close(context.WithoutCancel(ctx))

	var users []string
	for cur.Next(ctx) {
		var result struct {
			User string `bson:"user"`
		}
		if err := cur.Decode(&result); err != nil {
			continue
		}
		if result.User != "" {
			users = append(users, result.User)
		}
	}
	return users, cur.Err()
}

func (s *Storage) GetEmails(user string) ([]string, error) {
	result := &struct {
		Email []string
	}{}
	if err := s.emailsCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(result); err != nil {
		return nil, err
	}
	return result.Email, nil
}

func (s *Storage) GetAllEmails() ([]string, error) {
	cur, err := s.allEmailsCollection.Find(context.Background(), bson.M{})
	if err != nil {
		return nil, err
	}
	defer cur.Close(context.Background())

	if cur.Next(context.Background()) {
		var result struct {
			Emails []string
		}
		if err := cur.Decode(&result); err != nil {
			return nil, err
		}
		return result.Emails, nil
	}
	return nil, cur.Err()
}

func (s *Storage) CheckEmailExists(email string) bool {
	result := s.allEmailsCollection.FindOne(context.Background(), bson.M{"emails": email})
	return result.Err() == nil
}

func (s *Storage) GetFolders(email string) []*common.Folder {
	return []*common.Folder{
		{Name: common.Inbox, Custom: false},
		{Name: common.Sent, Custom: false},
		{Name: common.Trash, Custom: false},
		{Name: common.Spam, Custom: false},
	}
}

// emailOwners returns the login of the owner of each address.
func (s *Storage) emailOwners(ctx context.Context) (map[string]string, error) {
	cur, err := s.emailsCollection.Find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	var users []struct {
		User  string
		Email []string
	}
	if err := cur.All(ctx, &users); err != nil {
		return nil, err
	}
	owners := map[string]string{}
	for _, u := range users {
		for _, email := range u.Email {
			owners[email] = u.User
		}
	}
	return owners, nil
}

func (s *Storage) ReadEmailMaps() (map[string]string, error) {
	owners, err := s.emailOwners(context.Background())
	if err != nil {
		return nil, err
	}

	if s.vmailbox != nil {
		if err := s.vmailbox.EnsureConsistency(owners); err != nil {
			return nil, fmt.Errorf("unable to synchronize virtual mailbox map: %w", err)
		}
	}

	base := s.vmailboxBase
	if base == "" {
		base = config.DefaultMailboxBase
	}

	emailMaps := make(map[string]string, len(owners))
	for email := range owners {
		// Older versions accepted such addresses.
		if email != filepath.Base(email) || !filepath.IsLocal(email) {
			log.Printf("The address %q can't be the name of a mailbox file, it is ignored", email)
			continue
		}
		emailMaps[email] = filepath.Join(base, email)
	}
	return emailMaps, nil
}

func (s *Storage) removeAttachment(attachmentId string) error {
	if s.attachmentsPath == "" || attachmentId == "" {
		return nil
	}
	var failed error
	for _, sealed := range []bool{false, true} {
		attachmentPath := filepath.Join(s.attachmentsPath, mailcrypt.FileName(filepath.Base(attachmentId), sealed))
		if err := os.Remove(attachmentPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("Unable to remove attachment file: %s. Database inconsistency: %v", attachmentPath, err)
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// attachmentIDs returns the attachments of all mails of a mailbox.
func (s *Storage) attachmentIDs(user, email string) ([]string, error) {
	mailsCollection := s.db.Collection(qualifiedMailCollection(user))

	ctx, cancel := context.WithTimeout(context.Background(), wholeMailboxTimeout)
	defer cancel()
	cur, err := mailsCollection.Aggregate(ctx, bson.A{
		bson.M{"$match": bson.M{"email": email}},
		bson.M{"$project": bson.M{"mail.body.attachments": 1}},
		bson.M{"$unwind": "$mail.body.attachments"},
		bson.M{"$replaceRoot": bson.M{"newRoot": "$mail.body.attachments"}},
	})
	if err != nil {
		return nil, err
	}
	defer cur.Close(context.Background())

	var ids []string
	for cur.Next(ctx) {
		var attachment common.AttachmentHeader
		if err := cur.Decode(&attachment); err != nil {
			log.Printf("Unable to decode attachment: %v", err)
			continue
		}
		ids = append(ids, attachment.Id)
	}
	return ids, cur.Err()
}

func (s *Storage) RegisterNotifier(notifier common.Notifier) {
	if notifier != nil {
		s.notifiersLock.Lock()
		defer s.notifiersLock.Unlock()
		s.notifiers = append(s.notifiers, notifier)
	}
}

func (s *Storage) notifyNewMail(email string, mail common.MailMetadata) {
	s.notifiersLock.Lock()
	notifiersCopy := slices.Clone(s.notifiers)
	s.notifiersLock.Unlock()
	for _, notifier := range notifiersCopy {
		notifier.NotifyNewMail(email, mail)
	}
}

func (s *Storage) notifyMailboxUpdate(email string, stats []*common.FolderStat) {
	s.notifiersLock.Lock()
	notifiersCopy := slices.Clone(s.notifiers)
	s.notifiersLock.Unlock()
	for _, notifier := range notifiersCopy {
		notifier.NotifyMaiboxUpdate(email, stats)
	}
}

func (s *Storage) notifyMailboxUpdateForMail(user, id string, folders ...string) {
	metadata, err := s.GetMail(user, id)
	if err != nil {
		log.Printf("Unable to get mail metadata to update mailbox stat %v\n", err)
		return
	}

	if metadata.Trash {
		folders = append(folders, common.Trash)
	}

	var stats []*common.FolderStat
	stat, err := s.GetEmailStats(user, metadata.Email, metadata.Folder)
	if err == nil {
		stats = append(stats, stat)
	}
	for _, folder := range folders {
		if folder == "" || folder == metadata.Folder {
			continue
		}

		stat, err = s.GetEmailStats(user, metadata.Email, folder)
		if err == nil {
			stats = append(stats, stat)
		} else {
			log.Printf("Unable to update mailbox stat %v\n", err)
		}
	}
	if len(stats) > 0 {
		s.notifyMailboxUpdate(metadata.Email, stats)
	}
}
