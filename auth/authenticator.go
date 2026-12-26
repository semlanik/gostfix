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

package auth

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"gostfix/config"
	"gostfix/utils"

	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

type Authenticator struct {
	db               *mongo.Database
	usersCollection  *mongo.Collection
	tokensCollection *mongo.Collection
	sessionExpire    time.Duration
}

const (
	AdminPrivilege = 1 << iota
	SendMailPrivilege
)

func clientOptions(cfg config.DatabaseConfig) *options.ClientOptions {
	return options.Client().SetTimeout(time.Minute).ApplyURI(cfg.GetURI())
}

// NewAuthenticator connects to MongoDB using cfg and creates an Authenticator.
func NewAuthenticator(cfg config.DatabaseConfig, sessionExpire ...time.Duration) (*Authenticator, error) {
	client, err := mongo.Connect(clientOptions(cfg))
	if err != nil {
		return nil, err
	}

	expire := 24 * time.Hour
	if len(sessionExpire) > 0 {
		expire = sessionExpire[0]
	}

	return NewAuthenticatorFromDatabase(client.Database("gostfix"), expire), nil
}

// NewAuthenticatorFromDatabase constructs an Authenticator on an existing mongo.Database.
func NewAuthenticatorFromDatabase(database *mongo.Database, sessionExpire time.Duration) *Authenticator {
	return &Authenticator{
		db:               database,
		usersCollection:  database.Collection("users"),
		tokensCollection: database.Collection("tokens"),
		sessionExpire:    sessionExpire,
	}
}

// noUser returns a hash with the cost of those in the database.
var noUser = sync.OnceValue(func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte("nobody"), bcrypt.DefaultCost)
	return hash
})

func (a *Authenticator) CheckUser(user, password string) error {
	log.Printf("Check user: %s", user)
	result := struct {
		User     string
		Password string
	}{}
	err := a.usersCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(&result)
	if err != nil {
		// As slow as with a user, otherwise the time tells who exists.
		_ = bcrypt.CompareHashAndPassword(noUser(), []byte(password))
		return errors.New("invalid user or password")
	}

	if bcrypt.CompareHashAndPassword([]byte(result.Password), []byte(password)) != nil {
		return errors.New("invalid user or password")
	}
	return nil
}

func (a *Authenticator) addToken(user, token string) error {
	log.Printf("Add token: %s", user)
	expireDuration := a.sessionExpire
	if expireDuration <= 0 {
		expireDuration = 24 * time.Hour
	}
	_, err := a.tokensCollection.UpdateOne(context.Background(),
		bson.M{"user": user},
		bson.M{
			"$addToSet": bson.M{
				"token": bson.M{
					"token":  token,
					"expire": time.Now().Add(expireDuration).Unix(),
				},
			},
		},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return err
	}
	a.cleanupTokens(user)
	return nil
}

func (a *Authenticator) cleanupTokens(user string) {
	if len(user) == 0 || a.sessionExpire <= 0 {
		return
	}
	// In one step: a login or a request at the same time changes the list, too.
	expired := bson.M{"token": bson.M{"expire": bson.M{"$lt": time.Now().Unix()}}}
	if _, err := a.tokensCollection.UpdateOne(context.Background(), bson.M{"user": user}, bson.M{"$pull": expired}); err != nil {
		log.Printf("Unable to remove expired tokens of %s: %v", user, err)
	}
}

func (a *Authenticator) Login(user, password string) (string, bool) {
	if !utils.RegExpUtilsInstance().EmailChecker.MatchString(user) {
		return "", false
	}

	if a.CheckUser(user, password) != nil {
		return "", false
	}

	token := uuid.New().String()
	if err := a.addToken(user, token); err != nil {
		log.Printf("Unable to store login token for %s: %v", user, err)
		return "", false
	}
	return token, true
}

func (a *Authenticator) Logout(user, token string) error {
	a.cleanupTokens(user)

	_, err := a.tokensCollection.UpdateOne(context.Background(), bson.M{"user": user}, bson.M{"$pull": bson.M{"token": bson.M{"token": token}}})
	if err != nil {
		log.Printf("Unable to remove token %s", err)
	}

	return err
}

// LogoutOthers ends all sessions but the one of the token.
func (a *Authenticator) LogoutOthers(user, token string) error {
	_, err := a.tokensCollection.UpdateOne(context.Background(), bson.M{"user": user},
		bson.M{"$pull": bson.M{"token": bson.M{"token": bson.M{"$ne": token}}}})
	return err
}

// Verify is for requests of the user: it extends the session.
func (a *Authenticator) Verify(user, token string) bool {
	valid, err := a.Check(user, token)
	if err != nil {
		log.Printf("Unable to check the session of %s: %v", user, err)
	}
	if !valid {
		return false
	}
	a.Extend(user, token)
	return true
}

// Extend lets a session that Check found valid last longer.
func (a *Authenticator) Extend(user, token string) {
	if a.sessionExpire > 0 {
		_, err := a.tokensCollection.UpdateOne(context.Background(),
			bson.M{"user": user, "token.token": token},
			bson.M{"$set": bson.M{"token.$.expire": time.Now().Add(a.sessionExpire).Unix()}})
		if err != nil {
			log.Printf("Unable to update token expiration time for user %s", user)
		}
	}
}

// Check tells whether the session is valid and the user still exists. It doesn't
// extend the session. An error says nothing about the session.
func (a *Authenticator) Check(user, token string) (bool, error) {
	if token == "" || !utils.RegExpUtilsInstance().EmailChecker.MatchString(user) {
		return false, nil
	}
	session := bson.M{"token": token}
	if a.sessionExpire > 0 {
		session["expire"] = bson.M{"$gte": time.Now().Unix()}
	}
	found, err := exists(a.tokensCollection, bson.M{"user": user, "token": bson.M{"$elemMatch": session}})
	if err != nil || !found {
		return false, err
	}
	return exists(a.usersCollection, bson.M{"user": user})
}

func exists(collection *mongo.Collection, filter bson.M) (bool, error) {
	err := collection.FindOne(context.Background(), filter, options.FindOne().SetProjection(bson.M{"_id": 1})).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	return err == nil, err
}

func (a *Authenticator) CheckPrivileges(user string, privilege int) (bool, error) {
	log.Printf("Check privileges %d for user %s", privilege, user)
	result := struct {
		Privileges int
	}{}
	err := a.usersCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(&result)
	if err != nil {
		return false, errors.New("invalid user")
	}
	return result.Privileges&privilege != 0, nil
}
