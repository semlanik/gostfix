package db

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// The settings page stops to ask when it sees a failure or missing keys.
func TestConversionStatus(t *testing.T) {
	const user, first, second = "alice@example.com", "a@example.com", "b@example.com"
	s := &Storage{}
	c := &s.conversions
	check := func(step, email string, failed int, locked bool) {
		t.Helper()
		if f, l := c.status(email); f != failed || l != locked {
			t.Errorf("%s: %s has %d, %v, want %d, %v", step, email, f, l, failed, locked)
		}
	}
	c.finished(first, conversionResult{user: user, failed: 1})
	c.finished(second, conversionResult{user: user, locked: true})
	c.finished("c@example.com", conversionResult{user: "carol@example.com", failed: 2})
	check("finished", first, 1, false)
	check("finished", second, 0, true)

	s.requestConversion(user, nil)
	check("requested without keys", first, 0, false)
	check("requested without keys", second, 0, true)
	s.ResumeConversions(user, mailcrypt.NewAccountKey())
	check("requested with keys", second, 0, false)
	if _, key, ok := c.next(); !ok || key == nil {
		t.Fatal("the key isn't there")
	}
	check("running", first, 0, false)
	check("running", second, 0, false)
	check("other user", "c@example.com", 2, false)
}

// Another process may change the account while a mailbox is removed.
func TestRemoveKeyAgain(t *testing.T) {
	const user, email = "alice@example.com", "a@example.com"
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	account := func(revision string) bson.D {
		return mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: user}, {Key: "password", Value: "hash"},
			{Key: "keys", Value: accountKeys{Revision: revision, Mailboxes: []mailboxKey{{Email: email, State: common.EncryptionOn}}}}})
	}
	updated := func(n int) bson.D {
		return mtest.CreateSuccessResponse(bson.E{Key: "n", Value: n}, bson.E{Key: "nModified", Value: n})
	}
	mt.Run("changed once", func(mt *mtest.T) {
		mt.AddMockResponses(account("one"), updated(0), account("two"), updated(1))
		if err := NewStorageForTesting(mt.DB).removeKey(context.Background(), user, email); err != nil {
			mt.Fatal(err)
		}
		var last bson.Raw
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			last = e.Command
		}
		if got := last.Lookup("updates", "0", "q", "keys.revision").String(); got != `"two"` {
			mt.Errorf("the last update is based on %s", got)
		}
	})
	mt.Run("changed always", func(mt *mtest.T) {
		for range 10 {
			mt.AddMockResponses(account("one"), updated(0))
		}
		if err := NewStorageForTesting(mt.DB).removeKey(context.Background(), user, email); !errors.Is(err, common.ErrUserChanged) {
			mt.Errorf("error = %v", err)
		}
	})
}

// TestConversionQueries needs a real server: reading the next mail must not
// read all others, and a mail with the id 0 is converted once like all others.
func TestConversionQueries(t *testing.T) {
	const count = 500
	s := mongoStorage(t, nil, func(bson.Raw) {})
	ctx := context.Background()
	if err := s.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	mails := s.db.Collection(qualifiedMailCollection(mongoTestUser))
	for _, sealed := range []bool{false, true} {
		documents := make([]any, count)
		for i := range documents {
			id := primitive.ObjectID{11: byte(i), 10: byte(i >> 8)}
			document := bson.M{"email": mongoTestUser, "mail": bson.M{"body": bson.M{}}}
			if sealed {
				id[0] = 1
				document["sealed"] = sealedTexts{Key: "key"}
			}
			document["_id"] = id
			documents[i] = document
		}
		if _, err := mails.InsertMany(ctx, documents); err != nil {
			t.Fatal(err)
		}
	}
	keys := accountKeys{Mailboxes: []mailboxKey{{MailboxKey: mailcrypt.MailboxKey{ID: "key"}, Email: mongoTestUser, State: common.EncryptionSealing}}}
	if _, err := s.usersCollection.UpdateOne(ctx, bson.M{"user": mongoTestUser}, bson.M{"$set": bson.M{"keys": keys}}); err != nil {
		t.Fatal(err)
	}
	c := conversion{s: s, user: mongoTestUser, mailbox: keys.Mailboxes[0], mails: mails}
	for name, filter := range map[string]bson.M{
		"readable": readableFilter(mongoTestUser),
		"sealed":   {"email": mongoTestUser, "sealed.key": "key"},
	} {
		explain := bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: mails.Name()}, {Key: "filter", Value: filter},
			{Key: "sort", Value: bson.M{"_id": 1}}, {Key: "limit", Value: 1}}}, {Key: "verbosity", Value: "executionStats"}}
		result, err := s.db.RunCommand(ctx, explain).Raw()
		if err != nil {
			t.Fatal(err)
		}
		if n, ok := result.Lookup("executionStats", "totalKeysExamined").AsInt64OK(); !ok || n > 5 {
			t.Errorf("%s: %d keys are read for one mail", name, n)
		}
		seen := map[primitive.ObjectID]bool{}
		failed, err := c.each(ctx, filter, nil, func(_ context.Context, m *convertedMail) error {
			if seen[m.ID] {
				t.Fatalf("%s: %s comes again", name, m.ID.Hex())
			}
			seen[m.ID] = true
			return nil
		})
		if failed != 0 || err != nil || len(seen) != count {
			t.Errorf("%s: %d mails, %d failed, %v", name, len(seen), failed, err)
		}
	}
}

// A database that goes away isn't a problem of the mails.
func TestEachStopsWithoutDatabase(t *testing.T) {
	ctx := context.Background()
	s := mongoStorage(t, nil, func(bson.Raw) {}) // no conversions run beside it
	mails := s.db.Collection(qualifiedMailCollection(mongoTestUser))
	for range 3 {
		if _, err := mails.InsertOne(ctx, bson.M{"email": mongoTestUser}); err != nil {
			t.Fatal(err)
		}
	}
	keys := accountKeys{Mailboxes: []mailboxKey{{MailboxKey: mailcrypt.MailboxKey{ID: "key"}, Email: mongoTestUser, State: common.EncryptionSealing}}}
	if _, err := s.usersCollection.UpdateOne(ctx, bson.M{"user": mongoTestUser}, bson.M{"$set": bson.M{"keys": keys}}, options.Update().SetUpsert(true)); err != nil {
		t.Fatal(err)
	}
	conversion := conversion{s: s, user: mongoTestUser, mailbox: keys.Mailboxes[0], mails: mails}
	for _, tt := range []struct {
		err           error
		calls, failed int
	}{{fmt.Errorf("update: %w", mongo.CommandError{Code: 11600}), 1, 0}, {errors.New("damaged"), 3, 3}} {
		calls := 0
		failed, err := conversion.each(ctx, bson.M{"email": mongoTestUser}, nil, func(context.Context, *convertedMail) error { calls++; return tt.err })
		if calls != tt.calls || failed != tt.failed || tt.failed == 0 && !errors.Is(err, tt.err) || tt.failed > 0 && err != nil {
			t.Errorf("%v: %d calls, %d failed, %v", tt.err, calls, failed, err)
		}
	}
}

// lineCounter counts what is written to the log.
type lineCounter struct{ atomic.Int32 }

func (c *lineCounter) Write(p []byte) (int, error) {
	c.Add(1)
	return len(p), nil
}

// After an error of the database it goes on by itself, and the settings page shows
// a conversion that runs instead of mails that can't be changed.
func TestConversionAfterDatabaseError(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	mt.Run("retry", func(mt *mtest.T) {
		const user = "alice@example.com"
		down := mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 1, Message: "down"})
		found := mtest.CreateCursorResponse(0, "gostfix.users", mtest.FirstBatch, bson.D{{Key: "user", Value: user}, {Key: "keys", Value: bson.D{
			{Key: "mailboxes", Value: bson.A{bson.D{{Key: "email", Value: user}, {Key: "state", Value: common.EncryptionSealing}}}},
		}}})
		// The search and the account fail once, then the mails of the mailbox do.
		mt.AddMockResponses(down, found, down, found, down, found, down, found, down)
		var errs lineCounter
		log.SetOutput(&errs)
		defer log.SetOutput(os.Stderr)
		s := NewStorageForTesting(mt.DB)
		s.conversions.pause = time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); s.RunConversions(ctx) }()
		defer func() { cancel(); <-done }()
		for deadline := time.Now().Add(10 * time.Second); errs.Load() < 5; time.Sleep(time.Millisecond) {
			if failed, _ := s.conversions.status(user); failed != 0 {
				mt.Fatalf("%d mails can't be changed, but only the database is down", failed)
			}
			if time.Now().After(deadline) {
				mt.Fatal("the conversion didn't go on")
			}
		}
	})
}

// The login brought the key while a retry without it was waiting.
func TestRetryAfterRunWithKey(t *testing.T) {
	const user = "alice@example.com"
	s := &Storage{}
	c := &s.conversions
	s.ResumeConversions(user, mailcrypt.NewAccountKey())
	c.next()
	c.finished(user, conversionResult{user: user, failed: 1})
	s.retryConversion(user, nil)
	if _, _, ok := c.next(); ok {
		t.Error("a run without the key replaces the result")
	}
	if failed, locked := c.status(user); failed != 1 || locked {
		t.Errorf("status = %d, %v", failed, locked)
	}
	s.retryConversion(user, mailcrypt.NewAccountKey())
	if _, key, ok := c.next(); !ok || key == nil {
		t.Error("the retry with the key is missing")
	}
	// Turned off while the keys are locked: nobody else has requested this run.
	s.requestConversion(user, nil)
	c.next()
	s.retryConversion(user, nil)
	if _, _, ok := c.next(); !ok {
		t.Error("the retry without the key is missing")
	}
}

func TestUnavailable(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{mongo.CommandError{Code: 11600, Name: "InterruptedAtShutdown"}, true},
		{fmt.Errorf("mail: %w", mongo.CommandError{Code: 91}), true},
		{mongo.WriteException{Labels: []string{"RetryableWriteError"}}, true},
		{mongo.CommandError{Labels: []string{"NetworkError"}}, true},
		{context.DeadlineExceeded, true},
		{mongo.CommandError{Code: 2, Name: "BadValue"}, false},
		{os.ErrPermission, false},
		{nil, false},
	} {
		if got := unavailable(tt.err); got != tt.want {
			t.Errorf("unavailable(%v) = %v", tt.err, got)
		}
	}
}
