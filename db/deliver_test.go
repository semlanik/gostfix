package db

import (
	"context"
	"errors"
	"testing"

	"gostfix/common"
	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func deliveredMail() *common.Mail {
	return &common.Mail{Header: &common.MailHeader{Subject: "Hi"}, Body: &common.MailBody{PlainText: "text"}}
}

func TestDeliverMail(t *testing.T) {
	const alice, id = "alice@example.com", "0123456789abcdef01234567"
	mt := mongotest.New(t)
	user := mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "user", Value: alice}})
	// Without keys the mailbox isn't encrypted.
	keys := mongotest.CursorResponse("gostfix.users", bson.D{{Key: "user", Value: alice}})
	stat := func(name string) bson.D {
		return mongotest.CursorResponse("gostfix.mb", bson.D{{Key: name, Value: int32(1)}})
	}
	prepare := func(mt *mongotest.T, responses ...bson.D) (*Storage, *recordingNotifier) {
		s, rec := NewStorageForTesting(mt.DB), &recordingNotifier{}
		s.RegisterNotifier(rec)
		mt.AddMockResponses(responses...)
		mt.ClearEvents()
		return s, rec
	}
	silent := func(mt *mongotest.T, rec *recordingNotifier) {
		if len(rec.newMails) != 0 || len(rec.updates) != 0 {
			mt.Errorf("notified: %+v", rec)
		}
	}

	// The second ID is what an unset one looks like.
	for _, id := range []string{id, "000000000000000000000000"} {
		mt.Run("stores "+id, func(mt *mongotest.T) {
			s, rec := prepare(mt, user, keys, mongotest.SuccessResponse(), stat("total"), stat("unread"))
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
	mt.Run("exists", func(mt *mongotest.T) {
		s, rec := prepare(mt, user, keys, mongotest.WriteErrorsResponse(mongotest.WriteError{Code: 11000, Message: "duplicate key"}))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); !errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("database error", func(mt *mongotest.T) {
		s, rec := prepare(mt, user, keys, mongotest.CommandErrorResponse(mongotest.CommandError{Code: 1, Message: "failed"}))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil || errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("unknown state of the encryption", func(mt *mongotest.T) {
		s, rec := prepare(mt, user, mongotest.CommandErrorResponse(mongotest.CommandError{Code: 1, Message: "failed"}), mongotest.SuccessResponse())
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil {
			mt.Error("stored a mail that may have to be encrypted")
		}
		silent(mt, rec)
	})
	mt.Run("invalid id", func(mt *mongotest.T) {
		s, rec := prepare(mt)
		if err := s.DeliverMail(context.Background(), alice, "xyz", deliveredMail(), nil); err == nil || mt.GetStartedEvent() != nil {
			mt.Errorf("error = %v, or the database was asked", err)
		}
		silent(mt, rec)
	})
	mt.Run("unknown address", func(mt *mongotest.T) {
		s, rec := prepare(mt, mongotest.CursorResponse("gostfix.emails"))
		if err := s.DeliverMail(context.Background(), alice, id, deliveredMail(), nil); err == nil || errors.Is(err, ErrMailExists) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
	mt.Run("canceled", func(mt *mongotest.T) {
		s, rec := prepare(mt, user, keys, mongotest.SuccessResponse(), stat("total"), stat("unread"))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := s.DeliverMail(ctx, alice, id, deliveredMail(), nil); !errors.Is(err, context.Canceled) {
			mt.Errorf("error = %v", err)
		}
		silent(mt, rec)
	})
}

func TestHasEmail(t *testing.T) {
	mt := mongotest.New(t)
	for _, tt := range []struct {
		name     string
		response bson.D
		known    bool
		failed   bool
	}{
		{"known", mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "email", Value: "a@example.com"}}), true, false},
		{"unknown", mongotest.CursorResponse("gostfix.emails"), false, false},
		{"error", mongotest.CommandErrorResponse(mongotest.CommandError{Code: 1, Message: "failed"}), false, true},
	} {
		mt.Run(tt.name, func(mt *mongotest.T) {
			mt.AddMockResponses(tt.response)
			known, err := NewStorageForTesting(mt.DB).HasEmail(context.Background(), "a@example.com")
			if known != tt.known || (err != nil) != tt.failed {
				mt.Errorf("HasEmail = %v, %v", known, err)
			}
		})
	}
}
