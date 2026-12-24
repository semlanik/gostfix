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

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// mailIndex serves the mail list and the counters of the folders. It has every
// field they filter, sort and count by, so MongoDB only reads the mails of the
// page that is shown.
var mailIndex = mongo.IndexModel{Keys: bson.D{
	{Key: "email", Value: 1},
	{Key: "folder", Value: 1},
	{Key: "trash", Value: 1},
	{Key: "mail.header.date", Value: -1},
	{Key: "read", Value: 1},
}}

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
		if err := s.ensureMailIndex(ctx, qualifiedMailCollection(user)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ensureMailIndex also creates the collection if the user has no mail yet.
func (s *Storage) ensureMailIndex(ctx context.Context, collection string) error {
	_, err := s.db.Collection(collection).Indexes().CreateOne(ctx, mailIndex)
	if err != nil {
		return fmt.Errorf("index of %s: %w", collection, err)
	}
	return nil
}
