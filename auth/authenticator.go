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
	"time"

	"gostfix/config"
	"gostfix/utils"

	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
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

// NewAuthenticator connects to MongoDB using cfg and creates an Authenticator.
func NewAuthenticator(cfg config.DatabaseConfig, sessionExpire ...time.Duration) (*Authenticator, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.GetURI()))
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

func (a *Authenticator) CheckUser(user, password string) error {
	log.Printf("Check user: %s", user)
	result := struct {
		User     string
		Password string
	}{}
	err := a.usersCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(&result)
	if err != nil {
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
		options.Update().SetUpsert(true))
	if err != nil {
		return err
	}
	a.cleanupTokens(user)
	return nil
}

func (a *Authenticator) cleanupTokens(user string) {
	if len(user) == 0 {
		return
	}

	log.Printf("Cleanup tokens: %s", user)

	cur, err := a.tokensCollection.Aggregate(context.Background(),
		bson.A{
			bson.M{"$match": bson.M{"user": user}},
			bson.M{"$unwind": "$token"},
		})
	if err != nil {
		log.Printf("Unable to aggregate tokens for cleanup (%s): %v", user, err)
		return
	}
	defer cur.Close(context.Background())

	type tokenMetadata struct {
		Expire int64
		Token  string
	}

	tokensToKeep := bson.A{}
	now := time.Now().Unix()
	for cur.Next(context.Background()) {
		result := struct {
			Token *tokenMetadata
		}{
			Token: &tokenMetadata{},
		}

		err = cur.Decode(&result)
		if err == nil && result.Token != nil && result.Token.Expire >= now {
			tokensToKeep = append(tokensToKeep, result.Token)
		} else if result.Token != nil {
			log.Printf("Expired token found for %s : %d", user, result.Token.Expire)
		}
	}

	if _, err = a.tokensCollection.UpdateOne(context.Background(), bson.M{"user": user}, bson.M{"$set": bson.M{"token": tokensToKeep}}); err != nil {
		log.Printf("Unable to persist cleaned tokens for %s: %v", user, err)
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

func (a *Authenticator) checkToken(user, token string) error {
	if token == "" {
		return errors.New("invalid token")
	}

	cur, err := a.tokensCollection.Aggregate(context.Background(),
		bson.A{
			bson.M{"$match": bson.M{"user": user}},
			bson.M{"$unwind": "$token"},
			bson.M{"$match": bson.M{"token.token": token}},
		})
	if err != nil {
		log.Printf("Unable to check token for %s: %v", user, err)
		return err
	}
	defer cur.Close(context.Background())

	ok := false
	if cur.Next(context.Background()) {
		result := struct {
			Token struct {
				Expire int64
			}
		}{}

		err = cur.Decode(&result)
		ok = err == nil && (a.sessionExpire <= 0 || result.Token.Expire >= time.Now().Unix())
	}

	if ok {
		if a.sessionExpire > 0 {
			opts := options.Update().SetArrayFilters(options.ArrayFilters{
				Registry: bson.DefaultRegistry,
				Filters: bson.A{
					bson.M{"element.token": token},
				}})
			_, err = a.tokensCollection.UpdateOne(context.Background(),
				bson.M{
					"user": user,
				},
				bson.M{
					"$set": bson.M{
						"token.$[element].expire": time.Now().Add(a.sessionExpire).Unix(),
					},
				},
				opts)
			if err != nil {
				log.Printf("Unable to update token expiration time for user %s", user)
			}
		}
		return nil
	}

	return errors.New("token expired")
}

func (a *Authenticator) Verify(user, token string) bool {
	if !utils.RegExpUtilsInstance().EmailChecker.MatchString(user) {
		return false
	}

	return a.checkToken(user, token) == nil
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
