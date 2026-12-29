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
	"gostfix/internal/mongotest"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/bson"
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
	mt := mongotest.New(t)

	mt.Run("creates allEmails view when absent", func(mt *mongotest.T) {
		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.meta", bson.D{{Key: "format", Value: build.DataFormat}}),
			mongotest.CursorResponse("gostfix.$cmd.listCollections", bson.D{
				{Key: "name", Value: "users"},
				{Key: "type", Value: "collection"},
			}),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
		)
		s, err := NewStorageFromDatabase(mt.DB)
		if err != nil {
			mt.Fatalf("NewStorageFromDatabase: %v", err)
		}
		if s == nil {
			mt.Fatal("expected non-nil Storage")
		}
	})

	mt.Run("skips view creation when allEmails exists", func(mt *mongotest.T) {
		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.meta", bson.D{{Key: "format", Value: build.DataFormat}}),
			mongotest.CursorResponse("gostfix.$cmd.listCollections", bson.D{
				{Key: "name", Value: "allEmails"},
				{Key: "type", Value: "view"},
			}),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(),
		)
		if _, err := NewStorageFromDatabase(mt.DB); err != nil {
			mt.Fatalf("NewStorageFromDatabase: %v", err)
		}
	})
}

func TestStorage_UsersAndEmailsWithLMDB(t *testing.T) {
	mt := mongotest.New(t)

	mt.Run("AddUser and LMDB sync", func(mt *mongotest.T) {
		vm := vmailbox.NewVMailboxLMDB()
		if err := vm.Open(filepath.Join(mt.TempDir(), "vmailbox.lmdb")); err != nil {
			mt.Fatalf("open lmdb: %v", err)
		}
		defer vm.Close()

		s := NewStorageForTesting(mt.DB, WithVMailbox(vm))

		mt.AddMockResponses(
			// InsertOne user
			mongotest.SuccessResponse(),
			// tokens of an earlier user
			mongotest.SuccessResponse(),
			// addEmail: FindOne user
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// addEmail: GetAllEmails
			mongotest.CursorResponse("gostfix.allEmails"),
			// addEmail: UpdateOne emailsCollection
			mongotest.SuccessResponse(),
			// index of the mails
			mongotest.SuccessResponse(),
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

	mt.Run("RemoveUser removes emails and user record", func(mt *mongotest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			// GetEmails
			mongotest.CursorResponse("gostfix.emails", bson.D{
				{Key: "email", Value: bson.A{"alice@example.com"}},
			}),
			// RemoveEmails -> cleanupAttachments
			mongotest.CursorResponse("gostfix.mb"),
			// RemoveEmails -> FindOne ownership
			mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// RemoveEmails -> DeleteMany mails
			mongotest.SuccessResponse(),
			// RemoveEmails -> no keys to remove
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// RemoveEmails -> UpdateOne pull email
			mongotest.SuccessResponse(),
			// DeleteOne emailsCollection
			mongotest.SuccessResponse(),
			// DeleteOne usersCollection
			mongotest.SuccessResponse(),
			// DeleteOne tokensCollection
			mongotest.SuccessResponse(),
		)
		if err := s.RemoveUser("alice@example.com"); err != nil {
			mt.Fatalf("RemoveUser failed: %v", err)
		}
	})

	mt.Run("AddEmail rejects duplicate and invalid format", func(mt *mongotest.T) {
		s := NewStorageForTesting(mt.DB)

		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			mongotest.CursorResponse("gostfix.allEmails", bson.D{
				{Key: "emails", Value: bson.A{"alice@example.com"}},
			}),
		)
		if err := s.AddEmail("alice@example.com", "alice@example.com"); err == nil {
			mt.Error("AddEmail should reject existing email")
		}

		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			mongotest.CursorResponse("gostfix.allEmails"),
		)
		if err := s.AddEmail("alice@example.com", "not-an-email"); err == nil {
			mt.Error("AddEmail should reject invalid email format")
		}
	})

	mt.Run("AddUser reports an existing user", func(mt *mongotest.T) {
		mt.AddMockResponses(mongotest.WriteErrorsResponse(mongotest.WriteError{Code: 11000, Message: "duplicate key"}))
		if err := NewStorageForTesting(mt.DB).AddUser("alice@example.com", "secret123", ""); !errors.Is(err, ErrUserExists) {
			mt.Errorf("AddUser = %v, want ErrUserExists", err)
		}
	})

	mt.Run("AddEmail is refused in single mailbox mode", func(mt *mongotest.T) {
		s := NewStorageForTesting(mt.DB, WithSingleMailbox(true))
		if err := s.AddEmail("alice@example.com", "info@example.com"); !errors.Is(err, ErrSingleMailbox) {
			mt.Errorf("AddEmail = %v, want ErrSingleMailbox", err)
		}

		mt.AddMockResponses(
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(), // tokens
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			mongotest.CursorResponse("gostfix.allEmails"),
			mongotest.SuccessResponse(),
			mongotest.SuccessResponse(), // index of the mails
		)
		if err := s.AddUser("alice@example.com", "secret123", ""); err != nil {
			mt.Errorf("AddUser must still create the main email: %v", err)
		}
	})

	mt.Run("RemoveEmail blocks main email and removes alias", func(mt *mongotest.T) {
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
			mongotest.CursorResponse("gostfix.mb", bson.D{
				{Key: "id", Value: "att-123"},
			}),
			// FindOne email ownership
			mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// DeleteMany mails
			mongotest.SuccessResponse(),
			// no keys to remove
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// UpdateOne pull email
			mongotest.SuccessResponse(),
			// comparison of the map
			mongotest.CursorResponse("gostfix.emails"),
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

	mt.Run("UpdateUser, GetUsers, GetUserInfo, GetEmails, CheckEmailExists, ReadEmailMaps", func(mt *mongotest.T) {
		vm := vmailbox.NewVMailboxLMDB()
		if err := vm.Open(filepath.Join(mt.TempDir(), "vmailbox.lmdb")); err != nil {
			mt.Fatalf("open lmdb: %v", err)
		}
		defer vm.Close()
		_ = vm.Add("stale@example.com", "noop")

		s := NewStorageForTesting(mt.DB, WithVMailbox(vm), WithVMailboxBase("/spool"))

		mt.AddMockResponses(
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}),
			mongotest.SuccessResponse(), // tokens
		)
		if err := s.UpdateUser("alice@example.com", "newpass", "Alice Smith"); err != nil {
			mt.Fatalf("UpdateUser: %v", err)
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users",
			bson.D{{Key: "user", Value: "alice@example.com"}},
			bson.D{{Key: "user", Value: "bob@example.com"}},
		))
		users, err := s.GetUsers()
		if err != nil || !slices.Equal(users, []string{"alice@example.com", "bob@example.com"}) {
			mt.Fatalf("GetUsers = (%v, %v)", users, err)
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.users",
			bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "fullname", Value: "Alice Smith"}},
		))
		info, err := s.GetUserInfo("alice@example.com")
		if err != nil || info.User != "alice@example.com" || info.FullName != "Alice Smith" {
			mt.Fatalf("GetUserInfo = (%+v, %v)", info, err)
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.emails",
			bson.D{{Key: "email", Value: bson.A{"alice@example.com", "alias@example.com"}}},
		))
		emails, err := s.GetEmails("alice@example.com")
		if err != nil || len(emails) != 2 {
			mt.Fatalf("GetEmails = (%v, %v)", emails, err)
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.allEmails", bson.D{{Key: "emails", Value: bson.A{"alice@example.com"}}}))
		if !s.CheckEmailExists("alice@example.com") {
			mt.Error("CheckEmailExists should be true")
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.emails",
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

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.emails",
			bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "email", Value: bson.A{"alice@example.com", "../info@example.com"}}},
			bson.D{{Key: "user", Value: "bob@example.com"}, {Key: "email", Value: bson.A{"bob@example.com"}}},
		))
		if corrected, err := s.SyncAddresses(t.Context()); corrected != 4 || err != nil {
			mt.Errorf("SyncAddresses = %d, %v", corrected, err)
		}
		lmdbEmails, _ := vm.ReadAll()
		if !maps.Equal(lmdbEmails, map[string]string{"alice@example.com": "alice@example.com", "../info@example.com": "alice@example.com", "bob@example.com": "bob@example.com"}) {
			mt.Errorf("LMDB after SyncAddresses = %v", lmdbEmails)
		}

		folders := s.GetFolders("alice@example.com")
		if len(folders) != 4 {
			mt.Errorf("len(GetFolders) = %d, want 4", len(folders))
		}
	})
}

func TestStorage_MailOperationsAndNotifications(t *testing.T) {
	mt := mongotest.New(t)

	mt.Run("SaveMail notifies listeners", func(mt *mongotest.T) {
		s := NewStorageForTesting(mt.DB)
		rec := &recordingNotifier{}
		s.RegisterNotifier(rec)

		mt.AddMockResponses(
			// FindOne email -> user
			mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// no keys: the mailbox isn't encrypted
			mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: "alice@example.com"}}),
			// InsertOne mail
			mongotest.SuccessResponse(),
			// GetEmailStats total
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "total", Value: int32(3)}}),
			// GetEmailStats unread
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "unread", Value: int32(2)}}),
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

	mt.Run("GetMailList, GetMail, SetRead, UpdateMail, DeleteMail, CheckAttachment", func(mt *mongotest.T) {
		attDir := mt.TempDir()
		attPath := filepath.Join(attDir, "del-att")
		_ = os.WriteFile(attPath, []byte("x"), 0644)

		s := NewStorageForTesting(mt.DB, WithAttachmentsPath(attDir))
		oid := bson.NewObjectID()

		// GetMailList (Inbox & Trash)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb", bson.D{
			{Key: "_id", Value: oid},
			{Key: "email", Value: "alice@example.com"},
			{Key: "folder", Value: common.Inbox},
			{Key: "read", Value: false},
		}))
		list, err := s.GetMailList("alice@example.com", "alice@example.com", common.Inbox, &common.Frame{Skip: 1, Limit: 50})
		if err != nil || len(list) != 1 {
			mt.Fatalf("GetMailList = (%v, %v)", list, err)
		}

		mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb"))
		if _, err := s.GetMailList("alice@example.com", "alice@example.com", common.Trash, nil); err != nil {
			mt.Fatalf("GetMailList Trash: %v", err)
		}

		// GetMail invalid ObjectID
		if _, err := s.GetMail("alice@example.com", "not-hex"); err == nil {
			mt.Error("GetMail with invalid hex should fail")
		}

		// GetMail valid
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb", bson.D{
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
			mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}),
			mongotest.CursorResponse("gostfix.mb", bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
			}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "total", Value: int32(1)}}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.SetRead("alice@example.com", oid.Hex(), true); err != nil {
			mt.Fatalf("SetRead: %v", err)
		}

		// UpdateMail (move to trash)
		mt.AddMockResponses(
			// initial GetMail
			mongotest.CursorResponse("gostfix.mb", bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
			}),
			// UpdateOne
			mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}),
			// notifyMailboxUpdateForMail -> GetMail (now trash=true)
			mongotest.CursorResponse("gostfix.mb", bson.D{
				{Key: "_id", Value: oid},
				{Key: "email", Value: "alice@example.com"},
				{Key: "folder", Value: common.Inbox},
				{Key: "trash", Value: true},
			}),
			// stats for Inbox (2 aggregates) + Trash (2 aggregates)
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "total", Value: int32(0)}}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "unread", Value: int32(0)}}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "total", Value: int32(1)}}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.UpdateMail("alice@example.com", oid.Hex(), bson.M{"trash": true}); err != nil {
			mt.Fatalf("UpdateMail: %v", err)
		}

		// DeleteMail removes attachment from disk
		mt.AddMockResponses(
			mongotest.SuccessResponse(bson.E{Key: "value", Value: bson.D{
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
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "total", Value: int32(0)}}),
			mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "unread", Value: int32(0)}}),
		)
		if err := s.DeleteMail("alice@example.com", oid.Hex()); err != nil {
			mt.Fatalf("DeleteMail: %v", err)
		}
		if _, err := os.Stat(attPath); !os.IsNotExist(err) {
			mt.Error("DeleteMail should remove attachment file from disk")
		}
	})
}
