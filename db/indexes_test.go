package db

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func indexKeys() string {
	data, err := bson.Marshal(bson.D{
		{Key: "email", Value: int32(1)},
		{Key: "folder", Value: int32(1)},
		{Key: "trash", Value: int32(1)},
		{Key: "mail.header.date", Value: int32(-1)},
		{Key: "read", Value: int32(1)},
	})
	if err != nil {
		panic(err)
	}
	return bson.Raw(data).String()
}

var wantKeys = indexKeys()

// createIndexes drains events so a failed command cannot hide later attempts.
func createIndexes(mt *mtest.T) map[string]string {
	indexes := make(map[string]string)
	for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
		if event.CommandName != "createIndexes" {
			continue
		}
		collection := event.Command.Lookup("createIndexes").StringValue()
		indexes[collection] = event.Command.Lookup("indexes", "0", "key").Document().String()
	}
	return indexes
}

func TestEnsureIndexes(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("all users", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
				bson.D{{Key: "user", Value: "alice@example.com"}},
				bson.D{{Key: "user", Value: "bob@example.com"}},
			),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		mt.ClearEvents()
		if err := s.EnsureIndexes(context.Background()); err != nil {
			mt.Fatalf("EnsureIndexes: %v", err)
		}

		got := createIndexes(mt)
		want := map[string]string{
			qualifiedMailCollection("alice@example.com"): wantKeys,
			qualifiedMailCollection("bob@example.com"):   wantKeys,
		}
		if len(got) != len(want) {
			mt.Errorf("createIndexes commands = %v, want %d", got, len(want))
		}
		for collection, keys := range want {
			if got[collection] != keys {
				mt.Errorf("indexes for %s = %q, want %q", collection, got[collection], keys)
			}
		}
	})

	mt.Run("continues after an error", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
				bson.D{{Key: "user", Value: "alice@example.com"}},
				bson.D{{Key: "user", Value: "bob@example.com"}},
			),
			mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "no"}),
			mtest.CreateSuccessResponse(),
		)
		mt.ClearEvents()
		err := s.EnsureIndexes(context.Background())
		if err == nil {
			mt.Error("EnsureIndexes returned nil after a failed index creation")
		} else {
			if !strings.Contains(err.Error(), qualifiedMailCollection("alice@example.com")) {
				mt.Errorf("error %q does not name the collection", err)
			}
			// The collection name is safe to log; the user address is not.
			if strings.Contains(err.Error(), "alice@example.com") {
				mt.Errorf("error %q contains the user address", err)
			}
		}

		got := createIndexes(mt)
		for _, user := range []string{"alice@example.com", "bob@example.com"} {
			if _, ok := got[qualifiedMailCollection(user)]; !ok {
				mt.Errorf("no createIndexes command for %s", qualifiedMailCollection(user))
			}
		}
	})

	mt.Run("users can't be read", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "no"}))
		mt.ClearEvents()
		if err := s.EnsureIndexes(context.Background()); err == nil {
			mt.Error("EnsureIndexes returned nil when users could not be read")
		}
		if got := createIndexes(mt); len(got) != 0 {
			mt.Errorf("createIndexes commands = %v, want none", got)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := options.Client().SetMonitor(&event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) {
		if e.CommandName == "createIndexes" {
			cancel()
		}
	}})
	mt.RunOpts("stops if cancelled", mtest.NewOptions().ClientOptions(stop), func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
				bson.D{{Key: "user", Value: "alice@example.com"}},
				bson.D{{Key: "user", Value: "bob@example.com"}},
			),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		mt.ClearEvents()
		if err := s.EnsureIndexes(ctx); !errors.Is(err, context.Canceled) {
			mt.Errorf("error = %v, want %v", err, context.Canceled)
		}
		got := createIndexes(mt)
		if _, ok := got[qualifiedMailCollection("alice@example.com")]; !ok || len(got) != 1 {
			mt.Errorf("createIndexes commands = %v, want only the first", got)
		}
	})
}

func TestAddUserCreatesIndex(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("creates index", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(), // tokens
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
				bson.D{{Key: "user", Value: "alice@example.com"}},
			),
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch),
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(),
		)
		mt.ClearEvents()
		if err := s.AddUser("alice@example.com", "secret", "Alice"); err != nil {
			mt.Fatalf("AddUser: %v", err)
		}

		got := createIndexes(mt)
		collection := qualifiedMailCollection("alice@example.com")
		if len(got) != 1 || got[collection] != wantKeys {
			mt.Errorf("createIndexes commands = %v, want %s with %s", got, collection, wantKeys)
		}
	})

	mt.Run("index error is ignored", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		mt.AddMockResponses(
			mtest.CreateSuccessResponse(),
			mtest.CreateSuccessResponse(), // tokens
			mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch,
				bson.D{{Key: "user", Value: "alice@example.com"}},
			),
			mtest.CreateCursorResponse(0, "gostfix.allEmails", mtest.FirstBatch),
			mtest.CreateSuccessResponse(),
			mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "no"}),
		)
		mt.ClearEvents()
		if err := s.AddUser("alice@example.com", "secret", "Alice"); err != nil {
			mt.Fatalf("AddUser: %v", err)
		}

		got := createIndexes(mt)
		if _, ok := got[qualifiedMailCollection("alice@example.com")]; !ok {
			mt.Errorf("createIndexes commands = %v, want an attempt", got)
		}
	})
}

func TestGetMailListWithoutTexts(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))

	mt.Run("omits bodies", func(mt *mtest.T) {
		s := NewStorageForTesting(mt.DB)
		// Without the texts nothing may be left of the body.
		mt.AddMockResponses(mtest.CreateCursorResponse(0, "gostfix."+qualifiedMailCollection("alice@example.com"), mtest.FirstBatch,
			bson.D{{Key: "mail", Value: bson.D{{Key: "header", Value: bson.D{{Key: "subject", Value: "Hi"}}}}}}))
		mt.ClearEvents()
		list, err := s.GetMailList("alice@example.com", "alice@example.com", common.Inbox, &common.Frame{Skip: 50, Limit: 50})
		if err != nil || len(list) != 1 {
			mt.Fatalf("GetMailList = %v, %v", list, err)
		}
		if list[0].Mail.Header.Subject != "Hi" || list[0].Mail.Body == nil {
			mt.Errorf("mail = %v, the page needs a body", list[0].Mail)
		}

		found := false
		for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
			if event.CommandName != "aggregate" {
				continue
			}
			found = true
			stages, err := event.Command.Lookup("pipeline").Array().Values()
			if err != nil {
				mt.Fatalf("read pipeline: %v", err)
			}
			if len(stages) == 0 {
				mt.Fatal("aggregate pipeline is empty")
			}
			stage, err := stages[len(stages)-1].Document().Elements()
			if err != nil {
				mt.Fatalf("read last stage: %v", err)
			}
			if len(stage) != 1 || stage[0].Key() != "$project" {
				mt.Errorf("last stage = %v, want $project", stage)
				continue
			}
			projection, err := stage[0].Value().Document().Elements()
			if err != nil {
				mt.Fatalf("read $project: %v", err)
			}
			if len(projection) != 3 {
				mt.Errorf("$project has %d elements, want 3", len(projection))
				continue
			}
			plain, rich := false, false
			for _, element := range projection {
				switch element.Key() {
				case "mail.body.plaintext":
					plain = true
					if value, ok := element.Value().AsInt64OK(); !ok || value != 0 {
						mt.Errorf("mail.body.plaintext = %v, want 0", element.Value())
					}
				case "mail.body.richtext":
					rich = true
					if value, ok := element.Value().AsInt64OK(); !ok || value != 0 {
						mt.Errorf("mail.body.richtext = %v, want 0", element.Value())
					}
				case "sealed":
					if value, ok := element.Value().AsInt64OK(); !ok || value != 0 {
						mt.Errorf("sealed = %v, want 0", element.Value())
					}
				default:
					mt.Errorf("unexpected $project element %q", element.Key())
				}
			}
			if !plain || !rich {
				mt.Errorf("$project = %v, want both body fields", projection)
			}
		}
		if !found {
			mt.Error("no aggregate command was sent")
		}
	})
}

// Most mails have no attachment, they don't belong into its index.
func TestAttachmentIndex(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	mt.Run("sparse", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateSuccessResponse())
		mt.ClearEvents()
		if err := NewStorageForTesting(mt.DB).ensureMailIndexes(context.Background(), "mb"); err != nil {
			mt.Fatal(err)
		}
		// Both in one command: MongoDB reads the mails only once.
		index, err := mt.GetStartedEvent().Command.LookupErr("indexes", "1")
		if err != nil {
			mt.Fatal("no second index")
		}
		if order, ok := index.Document().Lookup("key", "mail.body.attachments.id").AsInt64OK(); !ok || order != 1 {
			mt.Errorf("index = %v", index)
		}
		if sparse, ok := index.Document().Lookup("sparse").BooleanOK(); !ok || !sparse {
			mt.Errorf("index = %v, want a sparse one", index)
		}
	})
}

// With $exists MongoDB may read every mail of a folder to count them.
func TestFolderFilter(t *testing.T) {
	want := bson.M{"email": "alice@example.com", "folder": common.Inbox, "trash": bson.M{"$ne": true}}
	if got := folderFilter("alice@example.com", common.Inbox); !reflect.DeepEqual(got, want) {
		t.Errorf("filter of the Inbox = %v, want %v", got, want)
	}
	want = bson.M{"email": "alice@example.com", "$or": bson.A{bson.M{"trash": true}, bson.M{"folder": common.Trash}}}
	if got := folderFilter("alice@example.com", common.Trash); !reflect.DeepEqual(got, want) {
		t.Errorf("filter of the Trash = %v, want %v", got, want)
	}
}
