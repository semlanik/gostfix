package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// trashIDs returns the mails that are in the trash now, always in the same order.
func (s *Storage) trashIDs(ctx context.Context, user, email string) ([]bson.ObjectID, error) {
	cur, err := s.db.Collection(qualifiedMailCollection(user)).Find(ctx, folderFilter(email, common.Trash),
		options.Find().SetProjection(bson.M{"_id": 1}))
	if err != nil {
		return nil, err
	}
	var mails []struct {
		ID bson.ObjectID `bson:"_id"`
	}
	if err := cur.All(ctx, &mails); err != nil {
		return nil, err
	}
	ids := make([]bson.ObjectID, len(mails))
	for i, m := range mails {
		ids[i] = m.ID
	}
	slices.SortFunc(ids, func(a, b bson.ObjectID) int { return bytes.Compare(a[:], b[:]) })
	return ids, nil
}

// scopeOf is different for every set of mails. Their number isn't enough: one mail
// can be restored while another one is moved to the trash.
func scopeOf(ids []bson.ObjectID) string {
	hash := sha256.New()
	for _, id := range ids {
		hash.Write(id[:])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// TrashScope returns the number of mails in the trash, and the scope for EmptyTrash.
func (s *Storage) TrashScope(user, email string) (total int, scope string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), wholeMailboxTimeout)
	defer cancel()
	ids, err := s.trashIDs(ctx, user, email)
	return len(ids), scopeOf(ids), err
}

// EmptyTrash deletes the mails in the trash of the mailbox. It deletes nothing and
// returns common.ErrTrashChanged if they aren't those of scope, which the user has
// confirmed. The result is right after an error, too. Each mail is deleted only if it
// is still in the trash: one that was restored meanwhile keeps its attachments.
func (s *Storage) EmptyTrash(user, email, scope string) (result common.EmptiedTrash, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), wholeMailboxTimeout)
	defer cancel()
	ids, err := s.trashIDs(ctx, user, email)
	if err != nil {
		return result, err
	}
	if scopeOf(ids) != scope {
		return result, common.ErrTrashChanged
	}

	mailsCollection := s.db.Collection(qualifiedMailCollection(user))
	onlyFiles := options.FindOneAndDelete().SetProjection(bson.M{"mail.body.attachments": 1})
	for _, id := range ids {
		filter := folderFilter(email, common.Trash)
		filter["_id"] = id
		// First the mail, see DeleteMail.
		var m *common.MailMetadata
		m, err = decodeMail(mailsCollection.FindOneAndDelete(ctx, filter, onlyFiles))
		if errors.Is(err, mongo.ErrNoDocuments) { // restored or deleted meanwhile
			err = nil
			continue
		}
		if err != nil {
			break
		}
		result.Deleted++
		for _, attachment := range m.Mail.GetBody().GetAttachments() {
			if s.removeAttachment(attachment.Id) != nil {
				result.FilesLeft++
				s.rememberAttachment(attachment.Id)
			}
		}
	}

	if result.Deleted > 0 {
		if stats, errStats := s.GetEmailStats(user, email, common.Trash); errStats == nil {
			s.notifyMailboxUpdate(email, []*common.FolderStat{stats})
		}
	}
	return result, err
}

// leftAttachments has the ids of attachments whose mail is deleted, but not their
// files. Without it nobody would know them anymore.
const leftAttachments = "leftAttachments"

const removalPause = time.Hour

func (s *Storage) rememberAttachment(id string) {
	_, err := s.db.Collection(leftAttachments).UpdateOne(context.Background(), bson.M{"_id": id},
		bson.M{"$set": bson.M{"failed": time.Now()}}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		log.Printf("Attachment %s has no mail anymore and has to be removed by hand: %v", id, err)
	}
}

// RunRemovals tries again to remove the files of deleted mails until ctx is done.
func (s *Storage) RunRemovals(ctx context.Context) {
	for {
		if err := s.removeLeftAttachments(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Unable to remove the attachments of deleted mails: %v", err)
		}
		select {
		case <-time.After(removalPause):
		case <-ctx.Done():
			return
		}
	}
}

func (s *Storage) removeLeftAttachments(ctx context.Context) error {
	if s.attachmentsPath == "" {
		return nil
	}
	collection := s.db.Collection(leftAttachments)
	cur, err := collection.Find(ctx, bson.M{})
	if err != nil {
		return err
	}
	var left []struct {
		ID     string `bson:"_id"`
		Failed time.Time
	}
	if err := cur.All(ctx, &left); err != nil {
		return err
	}
	for _, attachment := range left {
		// The same message delivered again has the same names: its files are needed.
		if !s.writtenAfter(attachment.ID, attachment.Failed) && s.removeAttachment(attachment.ID) != nil {
			continue // it is logged
		}
		if _, err := collection.DeleteOne(ctx, bson.M{"_id": attachment.ID}); err != nil {
			return err
		}
	}
	return nil
}

// moveUpdate returns the update for changes of a mail. Mails of old databases are in
// the trash because of their folder: whoever restores one has to change it, too, in
// the same step. Nobody knows where such a mail was before.
func moveUpdate(changes any) (any, error) {
	raw, err := bson.Marshal(changes)
	if err != nil {
		return nil, err
	}
	if trash, ok := bson.Raw(raw).Lookup("trash").BooleanOK(); !ok || trash {
		return bson.M{"$set": changes}, nil
	}
	return bson.A{
		bson.M{"$set": changes},
		bson.M{"$set": bson.M{"folder": bson.M{"$cond": bson.A{
			bson.M{"$eq": bson.A{"$folder", common.Trash}}, common.Inbox, "$folder"}}}},
	}, nil
}

// writtenAfter works before the new mail is stored, too: the files come first. The
// database keeps only the milliseconds of failed.
func (s *Storage) writtenAfter(attachmentID string, failed time.Time) bool {
	for _, sealed := range []bool{false, true} {
		info, err := os.Stat(filepath.Join(s.attachmentsPath, mailcrypt.FileName(filepath.Base(attachmentID), sealed)))
		if err == nil && info.Mode().IsRegular() && info.ModTime().Truncate(time.Millisecond).After(failed) {
			return true
		}
	}
	return false
}
