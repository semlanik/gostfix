/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package db

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gostfix/common"
	"gostfix/internal/build"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
)

type recordingNotifier struct {
	newMails []common.MailMetadata
	updates  [][]*common.FolderStat
}

func (r *recordingNotifier) NotifyMaiboxUpdate(email string, stats []*common.FolderStat) {
	r.updates = append(r.updates, stats)
}

func (r *recordingNotifier) NotifyNewMail(email string, m common.MailMetadata) {
	r.newMails = append(r.newMails, m)
}

func TestQualifiedMailCollection(t *testing.T) {
	c1 := qualifiedMailCollection("alice@example.com")
	c2 := qualifiedMailCollection("alice@example.com")
	c3 := qualifiedMailCollection("bob@example.com")
	if c1 != c2 {
		t.Errorf("not deterministic: %q vs %q", c1, c2)
	}
	if c1 == c3 {
		t.Errorf("expected distinct collection names for different users")
	}
	if len(c1) != 42 || c1[:2] != "mb" {
		t.Errorf("unexpected collection format: %q", c1)
	}
}

func TestStorage_NewStorageFromDatabase(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("creates allEmails view when absent", func(mt *mtest.T) {
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.meta", mtest.FirstBatch, bson.D{{Key: "format", Value: build.DataFormat}}),
			mtest.CreateCursorResponse(0, "gostfix.$cmd.listCollections", mtest.FirstBatch, bson.D{
				{Key: "name", Value: "users"},
				{Key: "type", Value: "collection"},
			}),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		s, err := NewStorageFromDatabase(mt.DB)
		if err != nil {
			mt.Fatalf("NewStorageFromDatabase: %v", err)
		}
		if s == nil {
			mt.Fatal("expected non-nil Storage")
		}
	})

	mt.Run("skips view creation when allEmails exists", func(mt *mtest.T) {
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.meta", mtest.FirstBatch, bson.D{{Key: "format", Value: build.DataFormat}}),
			mtest.CreateCursorResponse(0, "gostfix.$cmd.listCollections", mtest.FirstBatch, bson.D{
				{Key: "name", Value: "allEmails"},
				{Key: "type", Value: "view"},
			}),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		if _, err := NewStorageFromDatabase(mt.DB); err != nil {
			mt.Fatalf("NewStorageFromDatabase: %v", err)
		}
	})
}

func TestStorage_UsersAndEmailsWithLMDB(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("AddUser and LMDB sync", func(mt *mtest.T) {
		vm := vmailbox.NewVMailboxLMDB()
		if err := vm.Open(filepath.Join(mt.TempDir(), "vmailbox.lmdb")); err != nil {
			mt.Fatalf("open lmdb: %v", err)
		}
		defer vm.Close()

		s := NewStorageForTesting(mt.DB, WithVMailbox(vm))

		mt.AddMockResponses(
			// InsertOne user
			mtest.CreateSuccessResponse(),
			// tokens of an earlier user
			mtest.CreateSuccessResponse(),
			// addEmail: FindOne user
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// addEmail: GetAllEmails
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch),
			// addEmail: UpdateOne emailsCollection
			mtest.CreateSuccessResponse(),
			// index of the mails
			mtest.CreateSuccessResponse(),
		)

		if err := s.AddUser("alice@example.com", "secret", "Alice"); err != nil {
			mt.Fatalf("AddUser failed: %v", err)
		}

		all, err := vm.ReadAll()
		if err != nil {
			mt.Fatalf("vm.ReadAll: %v", err)
		}
		if !maps.Equal(all, map[string]string{"alice@example.com": "alice@example.com"}) {
			mt.Errorf("LMDB entries = %v, want [alice@example.com]", all)
		}
	})

	mt.Run("RemoveUser removes emails and user record", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			// GetEmails
			mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{
				{Key: "email", Value: bson.A{"alice@example.com"}},
			}),
			// RemoveEmails -> cleanupAttachments
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch),
			// RemoveEmails -> FindOne ownership
			mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// RemoveEmails -> DeleteMany mails
			mtest.CreateSuccessResponse(),
			// RemoveEmails -> no keys to remove
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// RemoveEmails -> UpdateOne pull email
			mtest.CreateSuccessResponse(),
			// DeleteOne emailsCollection
			mtest.CreateSuccessResponse(),
			// DeleteOne usersCollection
			mtest.CreateSuccessResponse(),
			// DeleteOne tokensCollection
			mtest.CreateSuccessResponse(),
		)
		if err := s.RemoveUser("alice@example.com"); err != nil {
			mt.Fatalf("RemoveUser failed: %v", err)
		}
	})

	mt.Run("AddEmail rejects duplicate and invalid format", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)

		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch, bson.D{
				{Key: "emails", Value: bson.A{"alice@example.com"}},
			}),
		)
		if err := s.AddEmail("alice@example.com", "alice@example.com"); err == nil {
			mt.Error("AddEmail should reject existing email")
		}

		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch),
		)
		if err := s.AddEmail("alice@example.com", "not-an-email"); err == nil {
			mt.Error("AddEmail should reject invalid email format")
		}
	})

	mt.Run("AddUser reports an existing user", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateWriteErrorsResponse(mtest.WriteError{Code: 11000, Message: "duplicate key"}))
		if err := NewStorageForTesting(mt.DB).AddUser("alice@example.com", "secret123", ""); !errors.Is(err, ErrUserExists) {
			mt.Errorf("AddUser = %v, want ErrUserExists", err)
		}
	})

	mt.Run("AddEmail is refused in single mailbox mode", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB, WithSingleMailbox(true))
		if err := s.AddEmail("alice@example.com", "info@example.com"); !errors.Is(err, ErrSingleMailbox) {
			mt.Errorf("AddEmail = %v, want ErrSingleMailbox", err)
		}

		mt.AddMockResponses(
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(), // tokens
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(), // index of the mails
		)
		if err := s.AddUser("alice@example.com", "secret123", ""); err != nil {
			mt.Errorf("AddUser must still create the main email: %v", err)
		}
	})

	mt.Run("RemoveEmail blocks main email and removes alias", func(mt *mtest.T) {
		vm := vmailbox.NewVMailboxLMDB()
		if err := vm.Open(filepath.Join(mt.TempDir(), "vmailbox.lmdb")); err != nil {
			mt.Fatalf("open lmdb: %v", err)
		}
		defer vm.Close()
		_ = vm.Add("alias@example.com", "alice@example.com")

		attDir := mt.TempDir()
		attFile := filepath.Join(attDir, "att-123")
		if err := os.WriteFile(attFile, []byte("payload"), 0644); err != nil {
			mt.Fatal(err)
		}

		s := NewStorageForTesting(mt.DB, WithVMailbox(vm), WithAttachmentsPath(attDir))

		if err := s.RemoveEmail("alice@example.com", "alice@example.com"); err == nil {
			mt.Fatal("RemoveEmail should block removing main email")
		}

		mt.AddMockResponses(
			// cleanupAttachments aggregate
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
				{Key: "id", Value: "att-123"},
			}),
			// FindOne email ownership
			mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// DeleteMany mails
			mtest.CreateSuccessResponse(),
			// no keys to remove
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// UpdateOne pull email
			mtest.CreateSuccessResponse(),
		)

		if err := s.RemoveEmail("alice@example.com", "alias@example.com"); err != nil {
			mt.Fatalf("RemoveEmail alias failed: %v", err)
		}
		if _, err := os.Stat(attFile); !os.IsNotExist(err) {
			mt.Errorf("expected attachment file %s to be deleted", attFile)
		}
		all, _ := vm.ReadAll()
		if len(all) != 0 {
			mt.Errorf("expected LMDB empty after removal, got %v", all)
		}
	})

	mt.Run("UpdateUser, GetUsers, GetUserInfo, GetEmails, CheckEmailExists, ReadEmailMaps", func(mt *mtest.T) {
		vm := vmailbox.NewVMailboxLMDB()
		if err := vm.Open(filepath.Join(mt.TempDir(), "vmailbox.lmdb")); err != nil {
			mt.Fatalf("open lmdb: %v", err)
		}
		defer vm.Close()
		_ = vm.Add("stale@example.com", "noop")

		s := NewStorageForTesting(mt.DB, WithVMailbox(vm), WithVMailboxBase("/spool"))

		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			mtest.CreateSuccessResponse(bson.E{Key: "n", Value: 1}),
			mtest.CreateSuccessResponse(), // tokens
		)
		if err := s.UpdateUser("alice@example.com", "newpass", "Alice Smith"); err != nil {
			mt.Fatalf("UpdateUser: %v", err)
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
			bson.D{{Key: "user", Value: "alice@example.com"}},
			bson.D{{Key: "user", Value: "bob@example.com"}},
		))
		users, err := s.GetUsers()
		if err != nil || !slices.Equal(users, []string{"alice@example.com", "bob@example.com"}) {
			mt.Fatalf("GetUsers = (%v, %v)", users, err)
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
			bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "fullname", Value: "Alice Smith"}},
		))
		info, err := s.GetUserInfo("alice@example.com")
		if err != nil || info.User != "alice@example.com" || info.FullName != "Alice Smith" {
			mt.Fatalf("GetUserInfo = (%+v, %v)", info, err)
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch,
			bson.D{{Key: "email", Value: bson.A{"alice@example.com", "alias@example.com"}}},
		))
		emails, err := s.GetEmails("alice@example.com")
		if err != nil || len(emails) != 2 {
			mt.Fatalf("GetEmails = (%v, %v)", emails, err)
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch, bson.D{{Key: "emails", Value: bson.A{"alice@example.com"}}}))
		if !s.CheckEmailExists("alice@example.com") {
			mt.Error("CheckEmailExists should be true")
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch,
			bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "email", Value: bson.A{"alice@example.com", "../info@example.com"}}},
			bson.D{{Key: "user", Value: "bob@example.com"}, {Key: "email", Value: bson.A{"bob@example.com"}}},
		))
		emailMaps, err := s.ReadEmailMaps()
		if err != nil {
			mt.Fatalf("ReadEmailMaps: %v", err)
		}
		if len(emailMaps) != 2 || emailMaps["alice@example.com"] != "/spool/alice@example.com" || emailMaps["bob@example.com"] != "/spool/bob@example.com" {
			mt.Errorf("unexpected emailMaps: %v", emailMaps)
		}
		lmdbEmails, _ := vm.ReadAll()
		if !maps.Equal(lmdbEmails, map[string]string{"alice@example.com": "alice@example.com", "../info@example.com": "alice@example.com", "bob@example.com": "bob@example.com"}) {
			mt.Errorf("LMDB after ReadEmailMaps = %v", lmdbEmails)
		}

		folders := s.GetFolders("alice@example.com")
		if len(folders) != 4 {
			mt.Errorf("len(GetFolders) = %d, want 4", len(folders))
		}
	})
}

func TestStorage_MailOperationsAndNotifications(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("SaveMail notifies listeners", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		rec := &recordingNotifier{}
		s.RegisterNotifier(rec)

		mt.AddMockResponses(
			// FindOne email -> user
			mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// no keys: the mailbox isn't encrypted
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: "alice@example.com"}}),
			// InsertOne mail
			mtest.CreateSuccessResponse(),
			// GetEmailStats total
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "total", Value: int32(3)}}),
			// GetEmailStats unread
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "unread", Value: int32(2)}}),
		)

		mail := &common.Mail{
			Header: &common.MailHeader{From: "bob@example.com", To: "alice@example.com", Subject: "Hi"},
			Body:   &common.MailBody{PlainText: "Body"},
		}
		if err := s.SaveMail("alice@example.com", common.Inbox, mail, false); err != nil {
			mt.Fatalf("SaveMail: %v", err)
		}
		if len(rec.newMails) != 1 || rec.newMails[0].Mail.Header.Subject != "Hi" {
			mt.Errorf("unexpected newMail notifications: %+v", rec.newMails)
		}
		if len(rec.updates) != 1 || len(rec.updates[0]) != 1 || rec.updates[0][0].Total != 3 || rec.updates[0][0].Unread != 2 {
			mt.Errorf("unexpected mailbox stat notifications: %+v", rec.updates)
		}
	})

	mt.Run("GetMailList, GetMail, SetRead, UpdateMail, DeleteMail, CheckAttachment", func(mt *mtest.T) {
		attDir := mt.TempDir()
		attPath := filepath.Join(attDir, "del-att")
		_ = os.WriteFile(attPath, []byte("x"), 0644)

		s := NewStorageForTesting(mt.DB, WithAttachmentsPath(attDir))
		oid := primitive.NewObjectID()

		// GetMailList (Inbox & Trash)
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
			{Key: "_id", Value: oid},
			{Key: "email", Value: "alice@example.com"},
			{Key: "folder", Value: common.Inbox},
			{Key: "read", Value: false},
		}))
		list, err := s.GetMailList("alice@example.com", "alice@example.com", common.Inbox, &common.Frame{Skip: 1, Limit: 50})
		if err != nil || len(list) != 1 {
			mt.Fatalf("GetMailList = (%v, %v)", list, err)
		}

		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch))
		if _, err := s.GetMailList("alice@example.com", "alice@example.com", common.Trash, nil); err != nil {
			mt.Fatalf("GetMailList Trash: %v", err)
		}

		// GetMail invalid ObjectID
		if _, err := s.GetMail("alice@example.com", "not-hex"); err == nil {
			mt.Error("GetMail with invalid hex should fail")
		}

		// GetMail valid
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
			{Key: "_id", Value: oid},
			{Key: "email", Value: "alice@example.com"},
			{Key: "folder", Value: common.Inbox},
		}))
		meta, err := s.GetMail("alice@example.com", oid.Hex())
		if err != nil || meta.Email != "alice@example.com" {
			mt.Fatalf("GetMail = (%+v, %v)", meta, err)
		}

		// SetRead
		mt.AddMockResponses(
			mtest.CreateSuccessResponse(),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
			}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "total", Value: int32(1)}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.SetRead("alice@example.com", oid.Hex(), true); err != nil {
			mt.Fatalf("SetRead: %v", err)
		}

		// UpdateMail (move to trash)
		mt.AddMockResponses(
			// initial GetMail
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
			}),
			// UpdateOne
			mtest.CreateSuccessResponse(),
			// notifyMailboxUpdateForMail -> GetMail (now trash=true)
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
				{Key: "trash", Value: true},
			}),
			// stats for Inbox (2 aggregates) + Trash (2 aggregates)
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "total", Value: int32(0)}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "unread", Value: int32(0)}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "total", Value: int32(1)}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.UpdateMail("alice@example.com", oid.Hex(), bson.M{"trash": true}); err != nil {
			mt.Fatalf("UpdateMail: %v", err)
		}

		// DeleteMail removes attachment from disk
		mt.AddMockResponses(
			mtest.CreateSuccessResponse(bson.E{Key: "value", Value: bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "mail", Value: bson.D{
					{Key: "body", Value: bson.D{
						{Key: "attachments", Value: bson.A{
							bson.D{{Key: "id", Value: "del-att"}},
						}},
					}},
				}},
			}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "total", Value: int32(0)}}),
			mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.DeleteMail("alice@example.com", oid.Hex()); err != nil {
			mt.Fatalf("DeleteMail: %v", err)
		}
		if _, err := os.Stat(attPath); !os.IsNotExist(err) {
			mt.Error("DeleteMail should remove attachment file from disk")
		}
	})
}
