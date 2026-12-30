package db

import (
	"context"
	"errors"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// oldMailIndex is the name of mailIndex until format 3, without the mark for spam.
const oldMailIndex = "email_1_folder_1_trash_1_mail.header.date_-1_read_1"

// migrateSpam is the migration from format 3 to 4. Spam was a folder that nothing
// used, now it is a mark that every mail has, like the one for the trash.
func migrateSpam(ctx context.Context, d Data) error {
	return convertMails(ctx, d, "folder or spam mark", convertSpam)
}

// convertSpam converts the mails of collection name to format 4. The start of the
// server creates the new index.
func convertSpam(ctx context.Context, d Data, name string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()

	inFolder := bson.M{"$eq": bson.A{"$folder", common.Spam}}
	isSpam := bson.M{"$or": bson.A{bson.M{"$eq": bson.A{"$spam", true}}, inFolder}}
	filter := bson.M{"$expr": bson.M{"$or": bson.A{inFolder, bson.M{"$ne": bson.A{bson.M{"$type": "$spam"}, "bool"}}}}}
	update := bson.A{bson.M{"$set": bson.M{"spam": isSpam, "folder": bson.M{"$cond": bson.A{inFolder, common.Inbox, "$folder"}}}}}

	collection := d.DB.Collection(name)
	result, err := collection.UpdateMany(ctx, filter, update)
	if err != nil {
		return 0, err
	}
	const indexNotFound = 27
	var failed mongo.CommandError
	if err := collection.Indexes().DropOne(ctx, oldMailIndex); err != nil && !(errors.As(err, &failed) && failed.Code == indexNotFound) {
		return 0, err
	}
	return result.ModifiedCount, nil
}
