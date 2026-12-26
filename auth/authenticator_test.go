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

	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
)

func TestAuthenticator_CheckUser(t *testing.T) {
	mt := mongotest.New(t)

	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}

	mt.Run("valid password", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users", bson.D{
			{Key: "user", Value: "alice@example.com"},
			{Key: "password", Value: string(hash)},
		}))
		if err := a.CheckUser("alice@example.com", "secret123"); err != nil {
			mt.Fatalf("CheckUser failed: %v", err)
		}
	})

	mt.Run("wrong password", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users", bson.D{
			{Key: "user", Value: "alice@example.com"},
			{Key: "password", Value: string(hash)},
		}))
		if err := a.CheckUser("alice@example.com", "wrong"); err == nil {
			mt.Fatal("CheckUser should fail for wrong password")
		}
	})

	mt.Run("user not found", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users"))
		if err := a.CheckUser("missing@example.com", "secret123"); err == nil {
			mt.Fatal("CheckUser should fail for missing user")
		}
	})
}

func TestAuthenticator_LoginLogout(t *testing.T) {
	mt := mongotest.New(t)

	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}

	mt.Run("invalid email rejected without db", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		if tok, ok := a.Login("not-an-email", "secret123"); ok || tok != "" {
			mt.Fatalf("Login with invalid email = (%q, %v), want (\"\", false)", tok, ok)
		}
	})

	mt.Run("valid login creates token and cleans up", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.users", bson.D{
				{Key: "user", Value: "alice@example.com"},
				{Key: "password", Value: string(hash)},
			}),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
		)

		tok, ok := a.Login("alice@example.com", "secret123")
		if !ok || tok == "" {
			mt.Fatalf("Login failed: tok=%q ok=%v", tok, ok)
		}
	})

	mt.Run("logout cleans up and pulls token", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
		)
		if err := a.Logout("alice@example.com", "tok-1"); err != nil {
			mt.Fatalf("Logout failed: %v", err)
		}
	})
}

func TestAuthenticator_Verify(t *testing.T) {
	mt := mongotest.New(t)

	mt.Run("invalid email or empty token", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		if a.Verify("bad-email", "tok") {
			mt.Error("Verify should fail for invalid email")
		}
		if a.Verify("alice@example.com", "") {
			mt.Error("Verify should fail for empty token")
		}
	})
}

func TestAuthenticator_CheckPrivileges(t *testing.T) {
	mt := mongotest.New(t)

	mt.Run("admin privilege granted", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users", bson.D{
			{Key: "privileges", Value: AdminPrivilege | SendMailPrivilege},
		}))
		ok, err := a.CheckPrivileges("admin@example.com", AdminPrivilege)
		if err != nil || !ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (true, nil)", ok, err)
		}
	})

	mt.Run("admin privilege denied", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users", bson.D{
			{Key: "privileges", Value: SendMailPrivilege},
		}))
		ok, err := a.CheckPrivileges("user@example.com", AdminPrivilege)
		if err != nil || ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (false, nil)", ok, err)
		}
	})

	mt.Run("unknown user returns error", func(mt *mongotest.T) {
		a := NewAuthenticatorFromDatabase(mt.DB, time.Hour)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users"))
		ok, err := a.CheckPrivileges("ghost@example.com", AdminPrivilege)
		if err == nil || ok {
			mt.Fatalf("CheckPrivileges = (%v, %v), want (false, err)", ok, err)
		}
	})
}
