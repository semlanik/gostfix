package db

import (
	"context"
	"errors"
	"html"
	"regexp"
	"slices"
	"time"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// searchTimeout is shorter than what the web interface waits. A search reads all
// mails of a folder or mailbox.
const searchTimeout = 20 * time.Second

// listProjection is for lists: they don't show the texts, but these are nearly all of the data.
var listProjection = bson.D{{Key: "mail.body.plaintext", Value: 0}, {Key: "mail.body.richtext", Value: 0}, {Key: "sealed", Value: 0}}

// searchFilter selects the mails that have the word in a header or in the text.
// Encrypted mails have no readable text, so only their headers count.
func searchFilter(word string) bson.M {
	contains := func(text string) bson.Regex { return bson.Regex{Pattern: regexp.QuoteMeta(text), Options: "i"} }
	fields := bson.A{}
	for _, field := range []string{"mail.header.subject", "mail.header.from", "mail.header.to", "mail.header.cc", "mail.body.plaintext"} {
		fields = append(fields, bson.M{field: contains(word)})
	}
	if escaped := html.EscapeString(word); escaped != word { // sent mails are stored escaped
		fields = append(fields, bson.M{"folder": common.Sent, "mail.body.plaintext": contains(escaped)})
	}
	return bson.M{"$or": fields}
}

// SearchMails returns a page of the mails that have all of the words, the newest
// first. It searches the folder, or with all every folder but the trash. A page
// after the last one is the last one.
func (s *Storage) SearchMails(ctx context.Context, user, email, folder string, all bool, words []string, page, pageSize int) (*common.FoundMails, error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	found, err := s.searchMails(ctx, user, email, folder, all, words, page, pageSize)
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return nil, common.ErrSearchTooLong
	}
	return found, err
}

func (s *Storage) searchMails(ctx context.Context, user, email, folder string, all bool, words []string, page, pageSize int) (*common.FoundMails, error) {
	collection := s.db.Collection(qualifiedMailCollection(user))
	filter := func() bson.M {
		if all {
			return bson.M{"email": email, "trash": false}
		}
		return folderFilter(email, folder)
	}

	matching := filter()
	conditions := bson.A{}
	for _, word := range words {
		conditions = append(conditions, searchFilter(word))
	}
	matching["$and"] = conditions
	// All ids: they are small, and the search has to read all mails anyway to count them.
	cur, err := collection.Find(ctx, matching, options.Find().SetProjection(bson.M{"_id": 1}).
		SetSort(bson.D{{Key: "mail.header.date", Value: -1}, {Key: "_id", Value: -1}}).SetAllowDiskUse(true))
	if err != nil {
		return nil, err
	}
	var matches []struct {
		ID bson.ObjectID `bson:"_id"`
	}
	if err := cur.All(ctx, &matches); err != nil {
		return nil, err
	}

	found := &common.FoundMails{Total: len(matches)}
	page = max(0, min(page, (len(matches)-1)/pageSize))
	ids := make([]bson.ObjectID, 0, pageSize)
	for _, match := range matches[page*pageSize : min(len(matches), (page+1)*pageSize)] {
		ids = append(ids, match.ID)
	}
	if len(ids) > 0 {
		if found.Mails, err = s.mailsInOrder(ctx, collection, ids); err != nil {
			return nil, err
		}
	}

	encrypted := filter()
	encrypted["sealed.key"] = bson.M{"$gt": ""}
	err = collection.FindOne(ctx, encrypted, options.FindOne().SetProjection(bson.M{"_id": 1})).Err()
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, err
	}
	found.HeadersOnly = err == nil
	return found, nil
}

// mailsInOrder reads mails without their texts. Those that were deleted meanwhile are missing.
func (s *Storage) mailsInOrder(ctx context.Context, collection *mongo.Collection, ids []bson.ObjectID) ([]*common.MailMetadata, error) {
	cur, err := collection.Find(ctx, bson.M{"_id": bson.M{"$in": ids}}, options.Find().SetProjection(listProjection))
	if err != nil {
		return nil, err
	}
	defer cur.Close(context.WithoutCancel(ctx))
	byID := map[string]*common.MailMetadata{}
	for cur.Next(ctx) {
		mail, err := decodeMail(cur)
		if err != nil {
			return nil, err
		}
		byID[mail.Id] = mail
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	mails := make([]*common.MailMetadata, len(ids))
	for i, id := range ids {
		mails[i] = byID[id.Hex()]
	}
	return slices.DeleteFunc(mails, func(m *common.MailMetadata) bool { return m == nil }), nil
}
