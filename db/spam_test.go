package db

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// A mail goes back to its folder without the mark, and the trash is stronger.
func TestSpamInMongoDB(t *testing.T) {
	inbox := storedMail{ID: bson.NewObjectID(), Email: mongoTestUser, Folder: common.Inbox, Mail: deliveredMail()}
	sent := storedMail{ID: bson.NewObjectID(), Email: mongoTestUser, Folder: common.Sent, Mail: deliveredMail()}
	s := mongoStorage(t, []storedMail{inbox, sent}, func(bson.Raw) {})
	rec := &recordingNotifier{}
	s.RegisterNotifier(rec)

	for _, step := range []struct {
		id      bson.ObjectID
		change  map[string]any
		want    string   // the folder that shows the mail
		updated []string // the counters that the pages get
	}{
		{inbox.ID, map[string]any{"spam": true}, common.Spam, []string{common.Inbox, common.Spam}},
		{inbox.ID, map[string]any{"read": true}, common.Spam, []string{common.Inbox, common.Spam}},
		{inbox.ID, map[string]any{"trash": true}, common.Trash, []string{common.Inbox, common.Spam, common.Trash}},
		{inbox.ID, map[string]any{"trash": false}, common.Spam, []string{common.Inbox, common.Spam, common.Trash}},
		{inbox.ID, map[string]any{"spam": false}, common.Inbox, []string{common.Inbox, common.Spam}},
		{sent.ID, map[string]any{"spam": true}, common.Spam, []string{common.Sent, common.Spam}},
		{sent.ID, map[string]any{"spam": false}, common.Sent, []string{common.Sent, common.Spam}},
	} {
		rec.updates = nil
		if err := s.UpdateMail(mongoTestUser, step.id.Hex(), &step.change); err != nil {
			t.Fatalf("%v: %v", step.change, err)
		}
		for _, folder := range s.GetFolders(mongoTestUser) {
			list, err := s.GetMailList(mongoTestUser, mongoTestUser, folder.Name, nil)
			if err != nil {
				t.Fatal(err)
			}
			found := slices.ContainsFunc(list, func(m *common.MailMetadata) bool { return m.Id == step.id.Hex() })
			if found != (folder.Name == step.want) {
				t.Errorf("%v: shown in %s: %v", step.change, folder.Name, found)
			}
			if stat, err := s.GetEmailStats(mongoTestUser, mongoTestUser, folder.Name); err != nil || int(stat.Total) != len(list) {
				t.Errorf("%v: %s has %v, %v, want %d", step.change, folder.Name, stat, err, len(list))
			}
		}
		if len(rec.updates) != 1 {
			t.Fatalf("%v: %d notifications", step.change, len(rec.updates))
		}
		var updated []string
		for _, stat := range rec.updates[0] {
			updated = append(updated, stat.Folder)
			if now, err := s.GetEmailStats(mongoTestUser, mongoTestUser, stat.Folder); err != nil || now.Total != stat.Total || now.Unread != stat.Unread {
				t.Errorf("%v: the pages get %v, want %v, %v", step.change, stat, now, err)
			}
		}
		slices.Sort(updated)
		if !slices.Equal(updated, step.updated) {
			t.Errorf("%v: counters of %v, want %v", step.change, updated, step.updated)
		}
	}
}

func TestReadAndDeleteSpamInMongoDB(t *testing.T) {
	m := storedMail{ID: bson.NewObjectID(), Email: mongoTestUser, Folder: common.Inbox, Spam: true, Mail: deliveredMail()}
	s := mongoStorage(t, []storedMail{m}, func(bson.Raw) {})
	unread := func(folder string) uint32 {
		t.Helper()
		stat, err := s.GetEmailStats(mongoTestUser, mongoTestUser, folder)
		if err != nil {
			t.Fatal(err)
		}
		return stat.Unread
	}
	if unread(common.Spam) != 1 || unread(common.Inbox) != 0 {
		t.Error("the unread mail isn't only counted as spam")
	}
	if err := s.SetRead(mongoTestUser, m.ID.Hex(), true); err != nil || unread(common.Spam) != 0 {
		t.Errorf("SetRead: %v, or it is still unread", err)
	}
	if err := s.DeleteMail(mongoTestUser, m.ID.Hex()); !errors.Is(err, common.ErrMailNotInTrash) {
		t.Errorf("spam was deleted without the trash: %v", err)
	}
	if err := s.UpdateMail(mongoTestUser, m.ID.Hex(), &map[string]any{"trash": true}); err != nil {
		t.Fatal(err)
	}
	total, scope, err := s.TrashScope(mongoTestUser, mongoTestUser)
	if err != nil || total != 1 {
		t.Fatalf("TrashScope = %d, %v", total, err)
	}
	if result, err := s.EmptyTrash(mongoTestUser, mongoTestUser, scope); err != nil || result.Deleted != 1 {
		t.Errorf("EmptyTrash = %v, %v", result, err)
	}
}

func TestMigrateSpamCommands(t *testing.T) {
	mt := mongotest.New(t)
	name := qualifiedMailCollection("alice@example.com")
	collections := mongotest.CursorResponse("gostfix.$cmd.listCollections",
		bson.D{{Key: "name", Value: "users"}, {Key: "type", Value: "collection"}}, bson.D{{Key: "name", Value: name}, {Key: "type", Value: "collection"}})
	updated := mongotest.SuccessResponse(bson.E{Key: "n", Value: 2}, bson.E{Key: "nModified", Value: 2})
	failed := func(code int32) bson.D {
		return mongotest.CommandErrorResponse(mongotest.CommandError{Code: code, Message: "failed", Name: "Failed"})
	}
	for _, tt := range []struct {
		name         string
		update, drop bson.D
		ok           bool
	}{
		{"converted", updated, mongotest.SuccessResponse(), true},
		{"without the old index", updated, failed(27), true},
		{"the index can't be dropped", updated, failed(8000), false},
		{"the mails can't be changed", failed(8000), mongotest.SuccessResponse(), false},
	} {
		mt.Run(tt.name, func(mt *mongotest.T) {
			mt.AddMockResponses(collections, tt.update, tt.drop)
			err := migrateSpam(context.Background(), Data{DB: mt.DB})
			if (err == nil) != tt.ok || err != nil && !strings.Contains(err.Error(), name) {
				mt.Errorf("err = %v", err)
			}
			for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
				switch e.CommandName {
				case "update":
					if got := e.Command.Lookup("update").StringValue(); got != name {
						mt.Errorf("changed %s", got)
					}
				case "dropIndexes":
					if got := e.Command.Lookup("index").StringValue(); got != oldMailIndex {
						mt.Errorf("dropped the index %s", got)
					}
				}
			}
		})
	}
}

func TestMigrateSpamInMongoDB(t *testing.T) {
	ctx := context.Background()
	s := mongoStorage(t, nil, func(bson.Raw) {})
	collection := s.db.Collection(qualifiedMailCollection(mongoTestUser))
	type want struct {
		folder      string
		trash, spam bool
	}
	wanted := map[bson.ObjectID]want{}
	add := func(folder string, trash bool, spam any, w want) {
		id := bson.NewObjectID()
		d := bson.D{{Key: "_id", Value: id}, {Key: "email", Value: mongoTestUser}, {Key: "folder", Value: folder}, {Key: "read", Value: false},
			{Key: "trash", Value: trash}, {Key: "mail", Value: deliveredMail()}}
		if spam != nil {
			d = append(d, bson.E{Key: "spam", Value: spam})
		}
		if _, err := collection.InsertOne(ctx, d); err != nil {
			t.Fatal(err)
		}
		wanted[id] = w
	}
	for _, trash := range []bool{false, true} {
		for _, spam := range []any{nil, bson.Null{}, false, "true"} {
			add(common.Inbox, trash, spam, want{common.Inbox, trash, false})
			add(common.Sent, trash, spam, want{common.Sent, trash, false})
			add(common.Spam, trash, spam, want{common.Inbox, trash, true})
		}
		add(common.Sent, trash, true, want{common.Sent, trash, true}) // converted before
	}
	old := mongo.IndexModel{Keys: bson.D{{Key: "email", Value: 1}, {Key: "folder", Value: 1}, {Key: "trash", Value: 1}, {Key: "mail.header.date", Value: -1}, {Key: "read", Value: 1}}}
	if name, err := collection.Indexes().CreateOne(ctx, old); err != nil || name != oldMailIndex {
		t.Fatalf("the old index is %q, %v", name, err)
	}

	if err := s.EnsureIndexes(ctx); err != nil { // the others stay
		t.Fatal(err)
	}

	for range 2 { // it may be repeated
		if err := migrateSpam(ctx, Data{DB: s.db}); err != nil {
			t.Fatal(err)
		}
		for id, w := range wanted {
			m, err := s.GetMail(mongoTestUser, id.Hex())
			if err != nil || (want{m.Folder, m.Trash, m.Spam}) != w {
				t.Errorf("%+v, %v, want %+v", m, err, w)
			}
		}
		total := uint32(0)
		for _, folder := range s.GetFolders(mongoTestUser) {
			stat, err := s.GetEmailStats(mongoTestUser, mongoTestUser, folder.Name)
			if err != nil {
				t.Fatal(err)
			}
			total += stat.Total
		}
		if int(total) != len(wanted) {
			t.Errorf("the folders show %d mails, want %d", total, len(wanted))
		}
		indexes, err := collection.Indexes().ListSpecifications(ctx)
		if err != nil || len(indexes) != 4 || slices.ContainsFunc(indexes, func(index mongo.IndexSpecification) bool { return index.Name == oldMailIndex }) {
			t.Errorf("indexes %v, %v, want the present ones and the one of _id", indexes, err)
		}
		add(common.Inbox, false, nil, want{common.Inbox, false, false}) // an interruption leaves old mails
	}
}
