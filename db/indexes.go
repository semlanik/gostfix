/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package db

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// indexTimeout is for a database that is slow and large.
const indexTimeout = time.Hour

// mailIndex serves the mail list and the counters of the folders. It has every
// field they filter, sort and count by, so MongoDB only reads the mails of the
// page that is shown.
func mailIndex() mongo.IndexModel {
	return mongo.IndexModel{Keys: bson.D{
		{Key: "email", Value: 1},
		{Key: "folder", Value: 1},
		{Key: "trash", Value: 1},
		{Key: "mail.header.date", Value: -1},
		{Key: "read", Value: 1},
	}}
}

// attachmentIndex finds the mail of an attachment before a download. It is
// sparse, because most mails have none.
func attachmentIndex() mongo.IndexModel {
	return mongo.IndexModel{
		Keys:    bson.D{{Key: "mail.body.attachments.id", Value: 1}},
		Options: options.Index().SetSparse(true),
	}
}

// sealedIndex counts encrypted mails and finds the ones to convert.
func sealedIndex() mongo.IndexModel {
	return mongo.IndexModel{Keys: bson.D{
		{Key: "email", Value: 1},
		{Key: "sealed.key", Value: 1},
		{Key: "_id", Value: 1},
	}}
}

// ensureUnique keeps two users from having the same name or address. Data that
// has them already works as before.
func (s *Storage) ensureUnique(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	user := func() mongo.IndexModel {
		return mongo.IndexModel{Keys: bson.M{"user": 1}, Options: options.Index().SetUnique(true)}
	}
	email := mongo.IndexModel{Keys: bson.M{"email": 1}, Options: options.Index().SetUnique(true).
		// Without the filter only one user could have an empty list.
		SetPartialFilterExpression(bson.M{"email": bson.M{"$gt": ""}})}
	for collection, model := range map[*mongo.Collection]mongo.IndexModel{
		s.usersCollection: user(), s.tokensCollection: user(),
	} {
		if _, err := collection.Indexes().CreateOne(ctx, model); err != nil {
			log.Printf("Unable to create an index of %s: %v", collection.Name(), err)
		}
	}
	if _, err := s.emailsCollection.Indexes().CreateMany(ctx, []mongo.IndexModel{user(), email}); err != nil {
		log.Printf("Unable to create the indexes of the addresses, one of them may belong to two users: %v", err)
	}
}

// EnsureIndexes creates missing indexes of all mail collections. Mails can be
// read and stored meanwhile.
func (s *Storage) EnsureIndexes(ctx context.Context) error {
	users, err := s.getUsers(ctx)
	if err != nil {
		return err
	}

	var errs []error
	for _, user := range users {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := s.ensureMailIndexes(ctx, qualifiedMailCollection(user)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ensureMailIndexes makes new models every time, because the driver writes names
// into them. It also creates the collection if the user has no mail yet.
func (s *Storage) ensureMailIndexes(ctx context.Context, collection string) error {
	ctx, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	_, err := s.db.Collection(collection).Indexes().CreateMany(ctx, []mongo.IndexModel{mailIndex(), attachmentIndex(), sealedIndex()})
	if err != nil {
		return fmt.Errorf("indexes of %s: %w", collection, err)
	}
	return nil
}
