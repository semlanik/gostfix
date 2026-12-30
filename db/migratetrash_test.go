package db

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestMigrateTrashCommands(t *testing.T) {
	mt := mongotest.New(t)
	alice, bob := qualifiedMailCollection("alice@example.com"), qualifiedMailCollection("bob@example.com")
	collections := func(names ...string) bson.D {
		var found []bson.D
		for _, name := range names {
			found = append(found, bson.D{{Key: "name", Value: name}, {Key: "type", Value: "collection"}})
		}
		return mongotest.CursorResponse("gostfix.$cmd.listCollections", found...)
	}
	updated := mongotest.SuccessResponse(bson.E{Key: "n", Value: 2}, bson.E{Key: "nModified", Value: 2})

	mt.Run("only the mails", func(mt *mongotest.T) {
		// "mb" alone, a short and a long one, and capital letters are no collections of mails.
		mt.AddMockResponses(collections("users", alice, "meta", "mb", alice[:41], bob+"0", strings.ToUpper(alice), bob), updated, updated)
		if err := migrateTrash(context.Background(), Data{DB: mt.DB}); err != nil {
			mt.Fatal(err)
		}
		var got []string
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			if e.CommandName == "update" {
				got = append(got, e.Command.Lookup("update").StringValue())
				updates := e.Command.Lookup("updates").String()
				for _, want := range []string{`"multi": true`, `"$type": "$trash"`, `"$expr"`, `"Inbox"`} {
					if !strings.Contains(updates, want) {
						mt.Errorf("updates = %s, want %s", updates, want)
					}
				}
			}
		}
		if strings.Join(got, " ") != alice+" "+bob {
			mt.Errorf("updated collections = %q, want %q", strings.Join(got, " "), alice+" "+bob)
		}
	})
	mt.Run("an error names the collection", func(mt *mongotest.T) {
		mt.AddMockResponses(collections(alice, bob), mongotest.CommandErrorResponse(mongotest.CommandError{Code: 8000, Message: "broken", Name: "Broken"}))
		if err := migrateTrash(context.Background(), Data{DB: mt.DB}); err == nil || !strings.Contains(err.Error(), alice) {
			mt.Errorf("err = %v", err)
		}
	})
	mt.RunOpts("many mails need time", options.Client().SetTimeout(operationTimeout), func(mt *mongotest.T) {
		mt.AddMockResponses(collections(alice), updated)
		if err := migrateTrash(context.Background(), Data{DB: mt.DB}); err != nil {
			mt.Fatal(err)
		}
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			if e.CommandName == "update" {
				if limit, _ := e.Command.Lookup("maxTimeMS").AsInt64OK(); limit <= 10*operationTimeout.Milliseconds() {
					mt.Errorf("maxTimeMS = %d: %s", limit, e.Command)
				}
				return
			}
		}
		mt.Error("no update")
	})
	mt.Run("the collections are unknown", func(mt *mongotest.T) {
		mt.AddMockResponses(mongotest.CommandErrorResponse(mongotest.CommandError{Code: 8000, Message: "broken", Name: "Broken"}))
		if err := migrateTrash(context.Background(), Data{DB: mt.DB}); err == nil {
			mt.Errorf("err = %v", err)
		}
	})
}

// oldMail is a mail as gostfix may have stored it. A nil value means that the field is missing.
type oldMail struct {
	id            bson.ObjectID
	folder, trash any
	wantFolder    string // where a restored mail is, or where it is without having been in the trash; "": in no folder
	wantTrash     bool
}

// null is stored, unlike nil.
var null = bson.Null{}

// oldMails has all combinations. The expected values are written down here and don't
// come from folderFilter: this is what the old versions showed.
func oldMails() []*oldMail {
	var mails []*oldMail
	for _, folder := range []any{common.Inbox, common.Sent, common.Spam, "Trash", "", nil} {
		for _, trash := range []any{true, false, nil, null} {
			m := &oldMail{id: bson.NewObjectID(), folder: folder, trash: trash}
			m.wantTrash = trash == true || folder == "Trash"
			if name, _ := folder.(string); name == common.Inbox || name == common.Sent || name == common.Spam {
				m.wantFolder = name
			} else if m.wantTrash {
				m.wantFolder = common.Inbox // else it would be nowhere once it is restored
			}
			mails = append(mails, m)
		}
	}
	// gostfix never wrote these, and can't show them.
	for _, trash := range []any{bson.A{true, false}, "true"} {
		mails = append(mails, &oldMail{id: bson.NewObjectID(), folder: common.Inbox, trash: trash, wantFolder: common.Inbox},
			&oldMail{id: bson.NewObjectID(), folder: "Trash", trash: trash, wantFolder: common.Inbox, wantTrash: true})
	}
	return mails
}

func (m *oldMail) document(email string) bson.D {
	d := bson.D{{Key: "_id", Value: m.id}, {Key: "email", Value: email}, {Key: "read", Value: false},
		{Key: "mail", Value: &common.Mail{Header: &common.MailHeader{Subject: m.String()}, Body: &common.MailBody{PlainText: "text"}}}}
	if m.folder != nil {
		d = append(d, bson.E{Key: "folder", Value: m.folder})
	}
	if m.trash != nil {
		d = append(d, bson.E{Key: "trash", Value: m.trash})
	}
	return d
}

func (m *oldMail) String() string { return fmt.Sprintf("folder %v, trash %v", m.folder, m.trash) }

func TestMigrateTrashInMongoDB(t *testing.T) {
	ctx := context.Background()
	s := mongoStorage(t, nil, func(bson.Raw) {})
	const removed = "removed@example.com" // has mails, but isn't in the collection users
	users := map[string][]*oldMail{mongoTestUser: oldMails(), removed: oldMails()}
	for user, mails := range users {
		for _, m := range mails {
			if _, err := s.db.Collection(qualifiedMailCollection(user)).InsertOne(ctx, m.document(user)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Not a collection of mails: it has to stay as it is.
	other := bson.M{"_id": "x", "folder": "Trash"}
	if _, err := s.db.Collection("other").InsertOne(ctx, other); err != nil {
		t.Fatal(err)
	}

	check := func() {
		t.Helper()
		for user, mails := range users {
			totals := map[string]uint32{}
			for _, m := range mails {
				got, err := s.GetMail(user, m.id.Hex())
				if err != nil {
					t.Fatalf("%s: %v", m, err)
				}
				if got.Trash != m.wantTrash || got.Folder != m.wantFolder || got.Mail.Header.Subject != m.String() || got.Mail.Body.PlainText != "text" || got.Read {
					t.Errorf("%s: %+v", m, got)
				}
				if m.wantTrash {
					totals[common.Trash]++
				} else {
					totals[m.wantFolder]++
				}
			}
			// The filters of format 3, the next migration changes the mails for the present ones.
			for _, folder := range []string{common.Inbox, common.Sent, common.Spam, common.Trash} {
				filter := bson.M{"email": user, "folder": folder, "trash": false}
				if folder == common.Trash {
					filter = bson.M{"email": user, "trash": true}
				}
				total, err := s.db.Collection(qualifiedMailCollection(user)).CountDocuments(ctx, filter)
				if err != nil || total != int64(totals[folder]) {
					t.Errorf("%s: %s: %d, %v, want %d", user, folder, total, err, totals[folder])
				}
			}
		}
	}
	for range 2 { // it may be repeated
		if err := migrateTrash(ctx, Data{DB: s.db}); err != nil {
			t.Fatal(err)
		}
		check()
	}

	// An interruption leaves old mails.
	late := &oldMail{id: bson.NewObjectID(), folder: "Trash", wantFolder: common.Inbox, wantTrash: true}
	users[mongoTestUser] = append(users[mongoTestUser], late)
	if _, err := s.db.Collection(qualifiedMailCollection(mongoTestUser)).InsertOne(ctx, late.document(mongoTestUser)); err != nil {
		t.Fatal(err)
	}
	if err := migrateTrash(ctx, Data{DB: s.db}); err != nil {
		t.Fatal(err)
	}
	check()

	// The next migration only marks the mails in the folder for spam.
	if err := migrateSpam(ctx, Data{DB: s.db}); err != nil {
		t.Fatal(err)
	}
	for user, mails := range users {
		totals := map[string]uint32{}
		for _, m := range mails {
			if m.wantTrash {
				totals[common.Trash]++
			} else {
				totals[m.wantFolder]++
			}
			spam := m.wantFolder == common.Spam
			if spam {
				m.wantFolder = common.Inbox
			}
			got, err := s.GetMail(user, m.id.Hex())
			if err != nil || got.Spam != spam || got.Folder != m.wantFolder || got.Trash != m.wantTrash {
				t.Errorf("%s: %+v, %v", m, got, err)
			}
		}
		for _, folder := range s.GetFolders(user) {
			if stat, err := s.GetEmailStats(user, user, folder.Name); err != nil || stat.Total != totals[folder.Name] {
				t.Errorf("%s: %s: %v, %v, want %d", user, folder.Name, stat, err, totals[folder.Name])
			}
		}
	}

	// Every mail in the trash can be restored, and is in a folder then.
	for user, mails := range users {
		for _, m := range mails {
			if m.wantTrash {
				if err := s.UpdateMail(user, m.id.Hex(), &map[string]any{"trash": false}); err != nil {
					t.Errorf("%s: %v", m, err)
				}
				m.wantTrash = false
			}
		}
	}
	check()

	var found bson.M
	if err := s.db.Collection("other").FindOne(ctx, bson.M{"_id": "x"}).Decode(&found); err != nil || len(found) != 2 || found["folder"] != "Trash" {
		t.Errorf("another collection was changed: %v, %v", found, err)
	}
}
