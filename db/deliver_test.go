package db

import (
	"context"
	"errors"
	"testing"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
)

func deliveredMail() *common.Mail {
	return &common.Mail{Header: &common.MailHeader{Subject: "Hi"}, Body: &common.MailBody{PlainText: "text"}}
}

func TestDeliverMail(t *testing.T) {
	const alice, id = "alice@example.com", "0123456789abcdef01234567"
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	user := mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{{Key: "user", Value: alice}})
	// Without keys the mailbox isn't encrypted.
	keys := mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: alice}})
	stat := func(name string) bson.D {
		return mtest.CreateCursorResponse(0, "gostfix.mb", mtest.FirstBatch, bson.D{{Key: name, Value: int32(1)}})
	}
	prepare := func(mt *mtest.T, responses ...bson.D) (*Storage, *recordingNotifier) {
		s, rec := NewStorageForTesting(mt.DB), &recordingNotifier{}
		s.RegisterNotifier(rec)
		mt.AddMockResponses(responses...)
		mt.ClearEvents()
		return s, rec
	}
	silent := func(mt *mtest.T, rec *recordingNotifier) {
		if len(rec.newMails) != 0 || len(rec.updates) != 0 {
			mt.Errorf("notified: %+v", rec)
		}
	}

	// The second ID is what an unset one looks like.
	for _, id := range []string{id, "000000000000000000000000"} {
		mt.Run("stores "+id, func(mt *mtest.T) {
			s, rec := prepare(mt, user, keys, mtest.CreateSuccessResponse(), stat("total"), stat("unread"))
			if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err != nil {
				mt.Fatal(err)
			}
			if len(rec.newMails) != 1 || len(rec.updates) != 1 || rec.newMails[0].Id != id || rec.newMails[0].Folder != common.Inbox || rec.newMails[0].Read {
				mt.Errorf("notified: %+v", rec)
			}
			for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
				if event.CommandName != "insert" {
					continue
				}
				// The web interface looks for an ObjectID, a string would never be found.
				stored, ok := event.Command.Lookup("documents", "0", "_id").ObjectIDOK()
				if !ok || stored.Hex() != id {
					mt.Errorf("_id = %v", event.Command.Lookup("documents", "0", "_id"))
				}
				if folder := event.Command.Lookup("documents", "0", "folder").StringValue(); folder != common.Inbox {
					mt.Errorf("folder = %q", folder)
				}
				if journal, ok := event.Command.Lookup("writeConcern", "j").BooleanOK(); !ok || !journal {
					mt.Error("the insert doesn't wait for the journal")
				}
				return
			}
			mt.Error("nothing was inserted")
		})
	}
	mt.Run("exists", func(mt *mtest.T) {
		s, rec := prepare(mt, user, keys, mtest.CreateWriteErrorsResponse(mtest.WriteError{Code: 11000, Message: "duplicate key"}))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); !errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("database error", func(mt *mtest.T) {
		s, rec := prepare(mt, user, keys, mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "failed"}))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil || errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("unknown state of the encryption", func(mt *mtest.T) {
		s, rec := prepare(mt, user, mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "failed"}), mtest.CreateSuccessResponse())
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil {
			mt.Error("stored a mail that may have to be encrypted")
		}
		silent(mt, rec)
	})
	mt.Run("invalid id", func(mt *mtest.T) {
		s, rec := prepare(mt)
		if err := s.DeliverMail(context.Background(), alice, "xyz", deliveredMail(), nil); err == nil || mt.GetStartedEvent() != nil {
			mt.Errorf("error = %v, or the database was asked", err)
		}
		silent(mt, rec)
	})
	mt.Run("unknown address", func(mt *mtest.T) {
		s, rec := prepare(mt, mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil || errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("canceled", func(mt *mtest.T) {
		s, rec := prepare(mt, user, keys, mtest.CreateSuccessResponse(), stat("total"), stat("unread"))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := s.DeliverMail(ctx, alice, id, deliveredMail(), nil); !errors.Is(err, context.Canceled) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
}

func TestHasEmail(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	for _, tt := range []struct {
		name     string
		response bson.D
		known    bool
		failed   bool
	}{
		{"known", mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch, bson.D{{Key: "email", Value: "a@example.com"}}), true, false},
		{"unknown", mtest.CreateCursorResponse(0, "gostfix.emails", mtest.FirstBatch), false, false},
		{"error", mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "failed"}), false, true},
	} {
		mt.Run(tt.name, func(mt *mtest.T) {
			mt.AddMockResponses(tt.response)
			known, err := NewStorageForTesting(mt.DB).HasEmail(context.Background(), "a@example.com")
			if known != tt.known || (err != nil) != tt.failed {
				mt.Errorf("HasEmail = %v, %v", known, err)
			}
		})
	}
}
