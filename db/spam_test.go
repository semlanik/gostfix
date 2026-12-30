package db

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"gostfix/common"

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
		}
		slices.Sort(updated)
		if !slices.Equal(updated, step.updated) {
			t.Errorf("%v: counters of %v, want %v", step.change, updated, step.updated)
		}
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
		for _, spam := range []any{nil, bson.Null{}, false} {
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
		if err != nil || len(indexes) != 1 {
			t.Errorf("indexes %s, %v, want only the one of _id", fmt.Sprint(indexes), err)
		}
	}
}
