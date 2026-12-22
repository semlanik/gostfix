/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package auth

import (
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
	"golang.org/x/crypto/bcrypt"
)

func TestAuthenticator_CheckUser(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}

	mt.Run("valid password", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{
			{Key: "user", Value: "alice@example.com"},
			{Key: "password", Value: string(hash)},
		}))
		if err := a.CheckUser("alice@example.com", "secret123"); err != nil {
			mt.Fatalf("CheckUser failed: %v", err)
		}
	})

	mt.Run("wrong password", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{
			{Key: "user", Value: "alice@example.com"},
			{Key: "password", Value: string(hash)},
		}))
		if err := a.CheckUser("alice@example.com", "wrong"); err == nil {
			mt.Fatal("CheckUser should fail for wrong password")
		}
	})

	mt.Run("user not found", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch))
		if err := a.CheckUser("missing@example.com", "secret123"); err == nil {
			mt.Fatal("CheckUser should fail for missing user")
		}
	})
}

func TestAuthenticator_LoginLogout(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}

	mt.Run("invalid email rejected without db", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		if tok, ok := a.Login("not-an-email", "secret123"); ok || tok != "" {
			mt.Fatalf("Login with invalid email = (%q, %v), want (\"\", false)", tok, ok)
		}
	})

	mt.Run("valid login creates token and cleans up", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{
				{Key: "user", Value: "alice@example.com"},
				{Key: "password", Value: string(hash)},
			}),
			mtest.CreateSuccessResponse(),
			mtest.CreateCursorResponse(0, "gostfix.tokens", mtest.FirstBatch, bson.D{
				{Key: "token", Value: bson.D{
					{Key: "token", Value: "old"},
					{Key: "expire", Value: time.Now().Add(-time.Hour).Unix()},
				}},
			}),
			mtest.CreateSuccessResponse(),
		)

		tok, ok := a.Login("alice@example.com", "secret123")
		if !ok || tok == "" {
			mt.Fatalf("Login failed: tok=%q ok=%v", tok, ok)
		}
	})

	mt.Run("logout cleans up and pulls token", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.tokens", mtest.FirstBatch),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		if err := a.Logout("alice@example.com", "tok-1"); err != nil {
			mt.Fatalf("Logout failed: %v", err)
		}
	})
}

func TestAuthenticator_Verify(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("invalid email or empty token", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		if a.Verify("bad-email", "tok") {
			mt.Error("Verify should fail for invalid email")
		}
		if a.Verify("alice@example.com", "") {
			mt.Error("Verify should fail for empty token")
		}
	})

	mt.Run("valid token succeeds and refreshes expiry", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.tokens", mtest.FirstBatch, bson.D{
				{Key: "token", Value: bson.D{
					{Key: "expire", Value: time.Now().Add(time.Hour).Unix()},
				}},
			}),
			mtest.CreateSuccessResponse(),
		)
		if !a.Verify("alice@example.com", "valid-tok") {
			mt.Error("Verify should succeed for non-expired token")
		}
	})

	mt.Run("expired token fails", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.tokens", mtest.FirstBatch, bson.D{
				{Key: "token", Value: bson.D{
					{Key: "expire", Value: time.Now().Add(-time.Hour).Unix()},
				}},
			}),
		)
		if a.Verify("alice@example.com", "expired-tok") {
			mt.Error("Verify should fail for expired token")
		}
	})

	mt.Run("zero sessionExpire accepts any existing token", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, 0)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.tokens", mtest.FirstBatch, bson.D{
				{Key: "token", Value: bson.D{
					{Key: "expire", Value: int64(1)},
				}},
			}),
		)
		if !a.Verify("alice@example.com", "old-tok") {
			mt.Error("Verify with sessionExpire=0 should succeed")
		}
	})
}

func TestAuthenticator_CheckPrivileges(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("admin privilege granted", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{
			{Key: "privileges", Value: AdminPrivilege | SendMailPrivilege},
		}))
		ok, err := a.CheckPrivileges("admin@example.com", AdminPrivilege)
		if err != nil || !ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (true, nil)", ok, err)
		}
	})

	mt.Run("admin privilege denied", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{
			{Key: "privileges", Value: SendMailPrivilege},
		}))
		ok, err := a.CheckPrivileges("user@example.com", AdminPrivilege)
		if err != nil || ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (false, nil)", ok, err)
		}
	})

	mt.Run("unknown user returns error", func(mt *mtest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch))
		ok, err := a.CheckPrivileges("ghost@example.com", AdminPrivilege)
		if err == nil || ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (false, err)", ok, err)
		}
	})
}
