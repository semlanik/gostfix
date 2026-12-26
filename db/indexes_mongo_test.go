package db

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	mongoTestURI  = "GOSTFIX_TEST_MONGODB" // for example mongodb://127.0.0.1:27017
	mongoTestUser = "alice@example.com"
	mongoTestNew  = "new@example.com" // has no mail
)

// storedMail is a mail as gostfix stores it. Old ones have no trash.
type storedMail struct {
	ID     bson.ObjectID `bson:"_id"`
	Email  string
	Mail   *common.Mail
	Folder string
	Read   bool
	Trash  *bool `bson:",omitempty"`
}

func attachmentID(mail int) string { return fmt.Sprint("attachment", mail) }

func (m storedMail) in(email, folder string) bool {
	trash := m.Trash != nil && *m.Trash
	if folder == common.Trash {
		return m.Email == email && (trash || m.Folder == common.Trash)
	}
	return m.Email == email && m.Folder == folder && !trash
}

// randomMails returns mails with different dates. One of otherFolders isn't in
// the Inbox.
func randomMails(seed uint64, count, textSize, otherFolders int) []storedMail {
	random := rand.New(rand.NewPCG(seed, 2))
	text := make([]byte, 2*textSize)
	for i := range text {
		text[i] = byte(' ' + random.IntN(94)) // hard to compress
	}
	others := []string{common.Sent, common.Trash, common.Spam}
	mails := make([]storedMail, count)
	for i, date := range random.Perm(count) {
		start := random.IntN(textSize)
		mails[i] = storedMail{
			ID:     bson.NewObjectID(),
			Email:  []string{mongoTestUser, mongoTestUser, mongoTestUser, "alice2@example.com"}[random.IntN(4)],
			Folder: common.Inbox,
			Read:   random.IntN(3) == 0,
			Mail: &common.Mail{
				Header: &common.MailHeader{From: "bob@example.com", Subject: fmt.Sprint(i), Date: int64(1600000000 + date)},
				Body:   &common.MailBody{PlainText: "text", RichText: string(text[start : start+textSize])},
			},
		}
		if random.IntN(otherFolders) == 0 {
			mails[i].Folder = others[random.IntN(len(others))]
		}
		if random.IntN(10) > 0 {
			trash := random.IntN(20) == 0
			mails[i].Trash = &trash
		}
		if random.IntN(8) == 0 {
			mails[i].Mail.Body.Attachments = []*common.AttachmentHeader{{Id: attachmentID(i), FileName: "file.pdf", ContentType: "application/pdf"}}
		}
	}
	return mails
}

// removeAttachmentFields leaves mails whose body has nothing but texts.
func removeAttachmentFields(t *testing.T, s *Storage) {
	collection := s.db.Collection(qualifiedMailCollection(mongoTestUser))
	if _, err := collection.UpdateMany(context.Background(), bson.M{"mail.body.attachments": nil}, bson.M{"$unset": bson.M{"mail.body.attachments": 1}}); err != nil {
		t.Fatal(err)
	}
}

// mongoStorage returns a storage in a database of its own. Commands go to sent.
func mongoStorage(t *testing.T, mails []storedMail, sent func(bson.Raw)) *Storage {
	uri := os.Getenv(mongoTestURI)
	if uri == "" {
		t.Skipf("%s isn't set", mongoTestURI)
	}
	ctx := context.Background()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetMonitor(&event.CommandMonitor{
		Started: func(_ context.Context, e *event.CommandStartedEvent) { sent(e.Command) },
	}))
	if err != nil {
		t.Fatal(err)
	}
	database := client.Database("gostfix_test_" + bson.NewObjectID().Hex())
	t.Cleanup(func() {
		if err := database.Drop(ctx); err != nil {
			t.Errorf("the test database is left: %v", err)
		}
		_ = client.Disconnect(ctx)
	})
	collection := database.Collection(qualifiedMailCollection(mongoTestUser))
	for part := range slices.Chunk(mails, 200) {
		documents := make([]any, len(part))
		for i := range part {
			documents[i] = part[i]
		}
		if _, err := collection.InsertMany(ctx, documents); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []string{mongoTestUser, mongoTestNew} {
		if _, err := database.Collection("users").InsertOne(ctx, bson.M{"user": user}); err != nil {
			t.Fatal(err)
		}
	}
	return NewStorageForTesting(database)
}

// checkMailbox compares all pages and counters with the ones calculated from mails.
func checkMailbox(t *testing.T, s *Storage, mails []storedMail) {
	t.Helper()
	for _, email := range []string{mongoTestUser, "alice2@example.com"} {
		for _, folder := range s.GetFolders(email) {
			var want []storedMail
			unread := uint32(0)
			for _, m := range mails {
				if m.in(email, folder.Name) {
					want = append(want, m)
					if !m.Read {
						unread++
					}
				}
			}
			slices.SortFunc(want, func(a, b storedMail) int { return cmp.Compare(b.Mail.Header.Date, a.Mail.Header.Date) })

			stat, err := s.GetEmailStats(mongoTestUser, email, folder.Name)
			if err != nil || int(stat.Total) != len(want) || stat.Unread != unread {
				t.Errorf("%s %s: counters %v, %v, want %d and %d", email, folder.Name, stat, err, len(want), unread)
			}
			for skip := 0; skip <= len(want); skip += 50 {
				list, err := s.GetMailList(mongoTestUser, email, folder.Name, &common.Frame{Skip: int32(skip), Limit: 50})
				page := want[skip:min(skip+50, len(want))]
				if len(page) > 0 {
					id := page[0].ID.Hex()
					if m, err := s.GetMail(mongoTestUser, id); err != nil || m.Id != id {
						t.Fatalf("%s %s: mail %s is %v, %v", email, folder.Name, id, m, err)
					}
				}
				if err != nil || len(list) != len(page) {
					t.Fatalf("%s %s from %d: %d mails, %v, want %d", email, folder.Name, skip, len(list), err, len(page))
				}
				for i, m := range list {
					w := page[i]
					if m.Mail.Body.PlainText != "" || m.Mail.Body.RichText != "" {
						t.Fatal("the list has the texts of the mails")
					}
					if m.Id != w.ID.Hex() || m.Read != w.Read || m.Mail.Header.Subject != w.Mail.Header.Subject || m.Mail.Header.From != w.Mail.Header.From ||
						len(m.Mail.Body.Attachments) != len(w.Mail.Body.Attachments) {
						t.Fatalf("%s %s: mail %d is %v, want %v", email, folder.Name, skip+i, m.Id, w.ID.Hex())
					}
				}
			}
		}
	}
}

// examined runs a query again and returns how many mails it read,
// and whether the whole collection.
func examined(t *testing.T, s *Storage, command bson.Raw) (int, bool) {
	t.Helper()
	var query bson.D
	for _, key := range []string{"aggregate", "pipeline", "cursor", "find", "filter", "projection", "limit", "singleBatch"} {
		if value, err := command.LookupErr(key); err == nil {
			query = append(query, bson.E{Key: key, Value: value})
		}
	}
	explain := bson.D{{Key: "explain", Value: query}, {Key: "verbosity", Value: "executionStats"}}
	result, err := s.db.RunCommand(context.Background(), explain).Raw()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := result.LookupErr("executionStats"); err != nil { // not all of the pipeline is done by the query engine
		result = result.Lookup("stages", "0", "$cursor").Document()
	}
	mails, ok := result.Lookup("executionStats", "totalDocsExamined").AsInt64OK()
	if !ok {
		t.Fatalf("no statistics in %v", result)
	}
	return int(mails), strings.Contains(result.Lookup("queryPlanner", "winningPlan").String(), "COLLSCAN")
}

// TestMailListWithMongoDB needs a real server, only that knows how it runs a query.
func TestMailListWithMongoDB(t *testing.T) {
	// MongoDB chooses the plan by the data, the last ones are like usual mailboxes.
	for seed, otherFolders := range []int{1, 2, 3, 100, 1000} {
		t.Run(fmt.Sprintf("1 of %d in other folders", otherFolders), func(t *testing.T) {
			testMailList(t, randomMails(uint64(seed), 2000, 2000, otherFolders))
		})
	}
}

func testMailList(t *testing.T, mails []storedMail) {
	var commands []bson.Raw
	record := false
	s := mongoStorage(t, mails, func(command bson.Raw) {
		_, noAggregate := command.LookupErr("aggregate")
		_, noFind := command.LookupErr("find")
		if record && (noAggregate == nil || noFind == nil) {
			commands = append(commands, slices.Clone(command))
		}
	})
	removeAttachmentFields(t, s)
	checkMailbox(t, s, mails)
	for range 2 { // every start does it
		if err := s.EnsureIndexes(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	checkMailbox(t, s, mails)
	for _, user := range []string{mongoTestUser, mongoTestNew} {
		indexes, err := s.db.Collection(qualifiedMailCollection(user)).Indexes().ListSpecifications(context.Background())
		if err != nil || len(indexes) != 4 {
			t.Errorf("%d indexes for %s, %v, want 4", len(indexes), user, err)
		}
	}
	if mail, err := s.GetMail(mongoTestUser, mails[0].ID.Hex()); err != nil || mail.Mail.Body.RichText != mails[0].Mail.Body.RichText {
		t.Errorf("a single mail doesn't have its text: %v", err)
	}

	record = true
	for _, folder := range s.GetFolders(mongoTestUser) {
		if _, err := s.GetEmailStats(mongoTestUser, mongoTestUser, folder.Name); err != nil {
			t.Fatal(err)
		}
		for _, skip := range []int32{0, 200} {
			if _, err := s.GetMailList(mongoTestUser, mongoTestUser, folder.Name, &common.Frame{Skip: skip, Limit: 50}); err != nil {
				t.Fatal(err)
			}
		}
	}
	record = false
	if want := 4 * len(s.GetFolders(mongoTestUser)); len(commands) != want {
		t.Fatalf("%d queries, want %d", len(commands), want)
	}
	for _, command := range commands {
		limit := 0
		if strings.Contains(command.Lookup("pipeline").String(), "$limit") {
			limit = 50
		}
		if read, all := examined(t, s, command); all || read > limit {
			t.Errorf("read %d mails, whole collection: %v: %v", read, all, command.Lookup("pipeline"))
		}
	}

	commands, record = nil, true
	var attachments int
	for i, m := range mails {
		if found := hasAttachment(s, attachmentID(i)); found != (len(m.Mail.Body.Attachments) > 0) {
			t.Fatalf("attachment of mail %d: %v", i, found)
		} else if found {
			attachments++
		}
	}
	record = false
	if attachments == 0 || len(commands) != len(mails) {
		t.Fatalf("%d attachments, %d queries", attachments, len(commands))
	}
	for _, command := range commands[len(commands)-20:] {
		if read, all := examined(t, s, command); all || read > 1 {
			t.Errorf("read %d mails, whole collection: %v: %v", read, all, command.Lookup("filter"))
		}
	}
}

// hasAttachment only asks the database, there are no files.
func hasAttachment(s *Storage, id string) bool {
	s.attachmentsPath = "/nonexistent"
	_, err := s.openAttachment(context.Background(), mongoTestUser, id, nil)
	return errors.As(err, new(*os.PathError))
}

// TestMailListTime shows how long the queries of one page view take.
func TestMailListTime(t *testing.T) {
	if os.Getenv("GOSTFIX_TEST_TIME") == "" {
		t.Skip("GOSTFIX_TEST_TIME isn't set")
	}
	s := mongoStorage(t, randomMails(1, 5000, 75000, 100), func(bson.Raw) {})
	view := func() time.Duration {
		start := time.Now()
		stats := func(folder string) {
			if _, err := s.GetEmailStats(mongoTestUser, mongoTestUser, folder); err != nil {
				t.Fatal(err)
			}
		}
		stats(common.Inbox)
		list, err := s.GetMailList(mongoTestUser, mongoTestUser, common.Inbox, &common.Frame{Limit: 50})
		if err != nil || len(list) != 50 {
			t.Fatalf("%d mails, %v", len(list), err)
		}
		for _, folder := range s.GetFolders(mongoTestUser) {
			stats(folder.Name)
		}
		return time.Since(start)
	}
	check := func() time.Duration {
		start := time.Now()
		if hasAttachment(s, "unknown") {
			t.Fatal("found an unknown attachment")
		}
		return time.Since(start)
	}
	view()
	before, checkBefore := view(), check()
	start := time.Now()
	if err := s.EnsureIndexes(context.Background()); err != nil {
		t.Fatal(err)
	}
	build := time.Since(start)
	view()
	t.Logf("page view: %v without the index, %v with it; it was built in %v", before, view(), build)
	check()
	t.Logf("check of an attachment: %v without the index, %v with it", checkBefore, check())
}
