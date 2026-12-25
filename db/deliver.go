/*
 * MIT License
 *
 * Copyright (c) 2022 Alexey Edelev <semlanik@gmail.com>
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
	"errors"

	"gostfix/common"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"
)

// ErrMailExists is returned by DeliverMail if the mail was stored before.
var ErrMailExists = common.ErrMailExists

// DeliverMail stores a new mail in the inbox of email and returns once it is in
// the journal of the database. id has 24 hex digits and becomes the _id, so the
// same mail can't be stored twice.
// key is what the attachments are encrypted with, see DeliveryKey. If the mailbox
// has another one now, nothing is stored and it returns common.ErrKeyChanged.
func (s *Storage) DeliverMail(ctx context.Context, email, id string, m *common.Mail, key *mailcrypt.MailboxKey) error {
	objectID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}
	// Postfix or the mailbox file forgets the mail afterwards.
	journaled := options.Collection().SetWriteConcern(writeconcern.Journaled())
	err = s.insertMail(ctx, objectID, email, common.Inbox, m, false, sameKey(key), journaled)
	if mongo.IsDuplicateKeyError(err) {
		return ErrMailExists
	}
	return err
}

func sameKey(key *mailcrypt.MailboxKey) func(*mailcrypt.MailboxKey) bool {
	return func(current *mailcrypt.MailboxKey) bool {
		if key == nil || current == nil {
			return key == current
		}
		return key.ID == current.ID
	}
}

// HasMail tells whether a mail with this id is stored in a mailbox of the owner
// of email.
func (s *Storage) HasMail(ctx context.Context, email, id string) (bool, error) {
	objectID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return false, err
	}
	user, err := s.userOf(ctx, email)
	if err != nil {
		return false, err
	}
	err = s.db.Collection(qualifiedMailCollection(user)).FindOne(ctx, bson.M{"_id": objectID},
		options.FindOne().SetProjection(bson.M{"_id": 1})).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	return err == nil, err
}

// HasEmail tells whether email is registered. An error is one of the database.
func (s *Storage) HasEmail(ctx context.Context, email string) (bool, error) {
	err := s.emailsCollection.FindOne(ctx, bson.M{"email": email}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	return err == nil, err
}
