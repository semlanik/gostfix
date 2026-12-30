package db

import (
	"context"
	"fmt"
	"log"
	"regexp"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// mailCollection is what qualifiedMailCollection returns.
var mailCollection = regexp.MustCompile(`^mb[0-9a-f]{40}$`)

// migrateTrash is the migration from format 2 to 3. In databases from before August
// 2020 mails are in the trash because of their folder, or have no mark at all.
func migrateTrash(ctx context.Context, d Data) error {
	return convertMails(ctx, d, "folder or trash mark", convertTrash)
}

// convertMails calls convert with the name of every collection of mails. It returns
// the number of mails that it has changed, what is for the log. It looks for the
// collections and not for the users: one may have been removed halfway.
func convertMails(ctx context.Context, d Data, what string, convert func(context.Context, Data, string) (int64, error)) error {
	names, err := d.DB.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return err
	}
	for _, name := range names {
		if !mailCollection.MatchString(name) {
			continue
		}
		converted, err := convert(ctx, d, name)
		if err != nil {
			return fmt.Errorf("mails in %s: %w", name, err)
		}
		if converted > 0 {
			log.Printf("Converted the %s of %d mails in %s", what, converted, name)
		}
	}
	return nil
}

// convertTrash converts the mails in the trash of collection name to format 3.
func convertTrash(ctx context.Context, d Data, name string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, indexTimeout) // Without a deadline of its own it would end after operationTimeout.
	defer cancel()

	wrongFolder := bson.M{"$eq": bson.A{"$folder", common.Trash}}
	marked := bson.M{"$eq": bson.A{"$trash", true}}
	inTrash := bson.M{"$or": bson.A{marked, wrongFolder}}
	unknown := bson.M{"$not": bson.A{bson.M{"$in": bson.A{"$folder", bson.A{common.Inbox, common.Sent, common.Spam}}}}}
	homeless := bson.M{"$and": bson.A{inTrash, unknown}} // Restoring it would leave it in no folder, nobody knows where it was before.

	filter := bson.M{"$expr": bson.M{"$or": bson.A{homeless, bson.M{"$ne": bson.A{bson.M{"$type": "$trash"}, "bool"}}}}}
	update := bson.A{bson.M{"$set": bson.M{"trash": inTrash, "folder": bson.M{"$cond": bson.A{homeless, common.Inbox, "$folder"}}}}}

	result, err := d.DB.Collection(name).UpdateMany(ctx, filter, update)
	if err != nil {
		return 0, err
	}
	return result.ModifiedCount, nil
}
