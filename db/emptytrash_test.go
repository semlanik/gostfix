package db

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/internal/mongotest"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"
)

// The mailbox isn't the main one of its user, so that a mix-up is noticed.
const (
	trashUser    = "alice@example.com"
	trashMailbox = "alias@example.com"
)

// mailboxNotifier also remembers whose counters they are.
type mailboxNotifier struct {
	recordingNotifier
	mailboxes []string
}

func (n *mailboxNotifier) NotifyMaiboxUpdate(email string, stats []*common.FolderStat) {
	n.mailboxes = append(n.mailboxes, email)
	n.recordingNotifier.NotifyMaiboxUpdate(email, stats)
}

// trashed is the answer of findAndModify for a mail with one attachment.
func trashed(id bson.ObjectID, attachment string) bson.D {
	return mongotest.SuccessResponse(bson.E{Key: "value", Value: bson.D{
		{Key: "_id", Value: id},
		{Key: "mail", Value: bson.D{{Key: "body", Value: bson.D{{Key: "attachments", Value: bson.A{
			bson.D{{Key: "id", Value: attachment}},
		}}}}}},
	}})
}

// trashTest has three mails in the trash, with the files first, second and third.
type trashTest struct {
	*mongotest.T
	s   *Storage
	rec *mailboxNotifier
	dir string
	ids []bson.ObjectID
}

func newTrashTest(mt *mongotest.T) *trashTest {
	c := &trashTest{T: mt, rec: &mailboxNotifier{}, dir: mt.TempDir()}
	for _, name := range []string{"first", "second", "third"} {
		if err := os.WriteFile(filepath.Join(c.dir, name), []byte("x"), 0600); err != nil {
			mt.Fatal(err)
		}
		c.ids = append(c.ids, bson.NewObjectID())
	}
	c.s = NewStorageForTesting(mt.DB, WithAttachmentsPath(c.dir))
	c.s.RegisterNotifier(c.rec)
	return c
}

func (c *trashTest) list() bson.D {
	return mongotest.CursorResponse("gostfix.mb",
		bson.D{{Key: "_id", Value: c.ids[0]}}, bson.D{{Key: "_id", Value: c.ids[1]}}, bson.D{{Key: "_id", Value: c.ids[2]}})
}

// check compares the files that are left, and the number of notifications.
func (c *trashTest) check(files string, updates int) {
	c.Helper()
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if got := strings.Join(left, " "); got != files {
		c.Errorf("files %q, want %q", got, files)
	}
	if len(c.rec.updates) != updates {
		c.Fatalf("%d notifications, want %d", len(c.rec.updates), updates)
	}
	for i, stats := range c.rec.updates {
		if len(stats) != 1 || stats[0].Folder != common.Trash || c.rec.mailboxes[i] != trashMailbox {
			c.Errorf("notification for %s: %v", c.rec.mailboxes[i], stats)
		}
	}
}

// checkTrashFilter: a command without it could delete a mail outside of the trash.
func (c *trashTest) checkTrashFilter(e *event.CommandStartedEvent, key string) bson.Raw {
	c.Helper()
	if collection, _ := e.Command.Lookup(e.CommandName).StringValueOK(); collection != qualifiedMailCollection(trashUser) {
		c.Errorf("%s: mails of another user: %s", e.CommandName, collection)
	}
	filter, ok := e.Command.Lookup(key).DocumentOK()
	if !ok {
		c.Fatalf("%s has no filter: %s", e.CommandName, e.Command)
	}
	if email, _ := filter.Lookup("email").StringValueOK(); email != trashMailbox {
		c.Errorf("%s: wrong mailbox: %s", e.CommandName, filter)
	}
	if either := filter.Lookup("$or").String(); either != `[{"trash": true},{"folder": "Trash"}]` {
		c.Errorf("%s doesn't look at the trash only: %s", e.CommandName, filter)
	}
	return filter
}

func TestEmptyTrash(t *testing.T) {
	mt := mongotest.New(t)
	broken := mongotest.CommandErrorResponse(mongotest.CommandError{Code: 8000, Message: "broken", Name: "Broken"})
	counter := mongotest.CursorResponse("gostfix.mb")

	mt.Run("deletes what is still in the trash", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		restored := mongotest.SuccessResponse(bson.E{Key: "value", Value: nil}) // the filter found nothing
		mt.AddMockResponses(c.list(), trashed(c.ids[0], "first"), restored, trashed(c.ids[2], "third"), counter, counter)
		if result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(c.ids)); result != (common.EmptiedTrash{Deleted: 2}) || err != nil {
			mt.Errorf("EmptyTrash = %v, %v", result, err)
		}
		c.check("second", 1)

		finds, deletions := 0, 0
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			switch e.CommandName {
			case "find":
				finds++
				c.checkTrashFilter(e, "filter")
			case "findAndModify":
				filter := c.checkTrashFilter(e, "query")
				if id, _ := filter.Lookup("_id").ObjectIDOK(); deletions >= len(c.ids) || id != c.ids[deletions] {
					mt.Errorf("deletion %d: %s", deletions, filter)
				}
				deletions++
			case "aggregate":
			default:
				mt.Errorf("unexpected command: %s", e.Command)
			}
		}
		if finds != 1 || deletions != 3 {
			mt.Errorf("%d find and %d findAndModify", finds, deletions)
		}
	})

	mt.Run("the trash is empty", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb"))
		if result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(nil)); result != (common.EmptiedTrash{Deleted: 0}) || err != nil {
			mt.Errorf("EmptyTrash = %v, %v", result, err)
		}
		c.check("first second third", 0)
	})

	mt.Run("an error in the middle", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		mt.AddMockResponses(c.list(), trashed(c.ids[0], "first"), broken, counter, counter)
		if result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(c.ids)); result != (common.EmptiedTrash{Deleted: 1}) || err == nil {
			mt.Errorf("EmptyTrash = %v, %v", result, err)
		}
		c.check("second third", 1)
	})

	mt.Run("the trash can not be read", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		mt.AddMockResponses(broken)
		if result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(c.ids)); result != (common.EmptiedTrash{Deleted: 0}) || err == nil {
			mt.Errorf("EmptyTrash = %v, %v", result, err)
		}
		c.check("first second third", 0)
	})
	mt.Run("other mails than the confirmed ones", func(mt *mongotest.T) {
		for name, confirmed := range map[string]func([]bson.ObjectID) []bson.ObjectID{
			"one more in the trash": func(ids []bson.ObjectID) []bson.ObjectID { return ids[:2] },
			"one less in the trash": func(ids []bson.ObjectID) []bson.ObjectID { return append(slices.Clone(ids), bson.NewObjectID()) },
			"another one":           func(ids []bson.ObjectID) []bson.ObjectID { return []bson.ObjectID{ids[0], ids[1], bson.NewObjectID()} },
		} {
			c := newTrashTest(mt)
			mt.AddMockResponses(c.list())
			result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(confirmed(c.ids)))
			if result != (common.EmptiedTrash{}) || !errors.Is(err, common.ErrTrashChanged) {
				mt.Errorf("%s: EmptyTrash = %v, %v", name, result, err)
			}
			c.check("first second third", 0)
		}
	})

	mt.Run("the scope doesn't depend on the order", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb",
			bson.D{{Key: "_id", Value: c.ids[2]}}, bson.D{{Key: "_id", Value: c.ids[0]}}, bson.D{{Key: "_id", Value: c.ids[1]}}))
		if total, scope, err := c.s.TrashScope(trashUser, trashMailbox); total != 3 || scope != scopeOf(c.ids) || err != nil {
			mt.Errorf("TrashScope = %d, %s, %v", total, scope, err)
		}
	})

	mt.Run("a file can not be removed", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		c.block("first")
		updated := mongotest.SuccessResponse(bson.E{Key: "n", Value: 1})
		mt.AddMockResponses(c.list(), trashed(c.ids[0], "first"), updated, trashed(c.ids[1], "second"), trashed(c.ids[2], "third"), counter, counter)
		if result, err := c.s.EmptyTrash(trashUser, trashMailbox, scopeOf(c.ids)); result != (common.EmptiedTrash{Deleted: 3, FilesLeft: 1}) || err != nil {
			mt.Errorf("EmptyTrash = %v, %v", result, err)
		}
		c.check("first", 1)
		remembered := 0
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			if e.CommandName == "update" {
				remembered++
				if text := e.Command.String(); !strings.Contains(text, leftAttachments) || !strings.Contains(text, `"first"`) {
					mt.Errorf("remembered: %s", text)
				}
			}
		}
		if remembered != 1 {
			mt.Errorf("%d attachments remembered", remembered)
		}
	})

	mt.Run("one mail", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		none := mongotest.SuccessResponse(bson.E{Key: "value", Value: nil})
		mt.AddMockResponses(none, mongotest.CursorResponse("gostfix.mb", bson.D{{Key: "n", Value: int32(1)}}))
		if err := c.s.DeleteMail(trashUser, c.ids[0].Hex()); !errors.Is(err, common.ErrMailNotInTrash) {
			mt.Errorf("restored: %v", err)
		}
		mt.AddMockResponses(none, counter)
		if err := c.s.DeleteMail(trashUser, c.ids[0].Hex()); !errors.Is(err, common.ErrMailNotFound) {
			mt.Errorf("deleted: %v", err)
		}
		c.check("first second third", 0)
		query := mt.GetStartedEvent().Command.Lookup("query").String()
		if !strings.Contains(query, c.ids[0].Hex()) || !strings.Contains(query, `"trash"`) || strings.Contains(query, `"email"`) {
			mt.Errorf("query: %s", query)
		}
	})

	mt.Run("the same message was delivered again", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		failed := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		for _, name := range []string{"first", "third"} { // second is written again
			if err := os.Chtimes(filepath.Join(c.dir, name), failed, failed.Add(400*time.Microsecond)); err != nil {
				mt.Fatal(err)
			}
		}
		if err := os.Rename(filepath.Join(c.dir, "third"), filepath.Join(c.dir, mailcrypt.FileName("third", true))); err != nil {
			mt.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c.dir, mailcrypt.FileName("sealed", true)), nil, 0600); err != nil {
			mt.Fatal(err)
		}
		var left []bson.D
		for _, name := range []string{"first", "second", "third", "sealed"} {
			left = append(left, bson.D{{Key: "_id", Value: name}, {Key: "failed", Value: failed}})
		}
		mt.AddMockResponses(mongotest.CursorResponse("gostfix."+leftAttachments, left...))
		for range left {
			mt.AddMockResponses(mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}))
		}
		if err := c.s.removeLeftAttachments(mt.Context()); err != nil {
			mt.Error(err)
		}
		c.check(mailcrypt.FileName("sealed", true)+" second", 0)
		forgotten := 0
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			if e.CommandName == "delete" {
				forgotten++
			}
		}
		if forgotten != len(left) {
			mt.Errorf("%d forgotten", forgotten)
		}
	})

	mt.Run("files are removed later", func(mt *mongotest.T) {
		c := newTrashTest(mt)
		c.block("first")
		mt.AddMockResponses(mongotest.CursorResponse("gostfix."+leftAttachments,
			bson.D{{Key: "_id", Value: "first"}, {Key: "failed", Value: time.Now().Add(time.Hour)}},
			bson.D{{Key: "_id", Value: "second"}, {Key: "failed", Value: time.Now().Add(time.Hour)}}),
			mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}))
		if err := c.s.removeLeftAttachments(mt.Context()); err != nil {
			mt.Error(err)
		}
		c.check("first third", 0)
		var forgotten []string
		for e := mt.GetStartedEvent(); e != nil; e = mt.GetStartedEvent() {
			if e.CommandName == "delete" {
				forgotten = append(forgotten, e.Command.Lookup("deletes").String())
			}
		}
		if len(forgotten) != 1 || !strings.Contains(forgotten[0], `"second"`) {
			mt.Errorf("forgotten: %q", forgotten)
		}
	})
}

// block makes it impossible to remove the file, for root as well.
func (c *trashTest) block(name string) {
	c.Helper()
	path := filepath.Join(c.dir, name)
	if err := errors.Join(os.Remove(path), os.MkdirAll(filepath.Join(path, "x"), 0700)); err != nil {
		c.Fatal(err)
	}
}

func TestMoveUpdate(t *testing.T) {
	folder := `{"$set": {"folder": {"$cond": [{"$eq": ["$folder","Trash"]},"Inbox","$folder"]}}}`
	for _, test := range []struct {
		changes map[string]any
		want    string
	}{
		{map[string]any{"trash": true}, `{"u": {"$set": {"trash": true}}}`},
		{map[string]any{"read": false}, `{"u": {"$set": {"read": false}}}`},
		{map[string]any{"trash": false}, `{"u": [{"$set": {"trash": false}},` + folder + `]}`},
	} {
		update, err := moveUpdate(&test.changes)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bson.Marshal(bson.M{"u": update})
		if got := bson.Raw(raw).String(); got != test.want || err != nil {
			t.Errorf("%v: %s, %v, want %s", test.changes, got, err, test.want)
		}
	}
}

func TestEmptyTrashInMongoDB(t *testing.T) {
	yes := true
	stored := func(email, folder string, trash *bool, files ...string) storedMail {
		m := storedMail{ID: bson.NewObjectID(), Email: email, Folder: folder, Trash: trash,
			Mail: &common.Mail{Header: &common.MailHeader{}, Body: &common.MailBody{}}}
		for _, file := range files {
			m.Mail.Body.Attachments = append(m.Mail.Body.Attachments, &common.AttachmentHeader{Id: file})
		}
		return m
	}
	const other = "alice2@example.com"
	legacy := stored(mongoTestUser, common.Trash, nil, "legacy")
	late := stored(mongoTestUser, common.Inbox, nil, "late")
	s := mongoStorage(t, []storedMail{
		stored(mongoTestUser, common.Inbox, &yes, "blocked"),
		stored(mongoTestUser, common.Trash, nil, "old"), // of an old database
		legacy, late,
		stored(other, common.Inbox, &yes),
		stored(other, common.Inbox, nil),
	}, func(bson.Raw) {})
	s.attachmentsPath = t.TempDir()
	path := func(name string) string { return filepath.Join(s.attachmentsPath, name) }
	for _, name := range []string{"old", "legacy", "late"} {
		if err := os.WriteFile(path(name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(path("blocked/x"), 0700); err != nil {
		t.Fatal(err)
	}
	exists := func(name string, want bool) {
		t.Helper()
		if _, err := os.Stat(path(name)); (err == nil) != want {
			t.Errorf("%s: %v, want it to exist: %v", name, err, want)
		}
	}
	check := func(email, folder string, total uint32) {
		t.Helper()
		if stat, err := s.GetEmailStats(mongoTestUser, email, folder); err != nil || stat.Total != total {
			t.Errorf("%s of %s: %v, %v, want %d", folder, email, stat, err, total)
		}
	}
	scope := func(email string, want int) string {
		t.Helper()
		total, scope, err := s.TrashScope(mongoTestUser, email)
		if total != want || err != nil {
			t.Errorf("TrashScope of %s = %d, %v, want %d", email, total, err, want)
		}
		return scope
	}
	empty := func(email, scope string, want common.EmptiedTrash, wantErr error) {
		t.Helper()
		if result, err := s.EmptyTrash(mongoTestUser, email, scope); result != want || !errors.Is(err, wantErr) {
			t.Errorf("EmptyTrash of %s = %v, %v, want %v, %v", email, result, err, want, wantErr)
		}
	}
	move := func(m storedMail, trash bool) {
		t.Helper()
		if err := s.UpdateMail(mongoTestUser, m.ID.Hex(), &map[string]any{"trash": trash}); err != nil {
			t.Error(err)
		}
	}
	empty(other, scope(other, 1), common.EmptiedTrash{Deleted: 1}, nil)
	check(other, common.Trash, 0)
	check(other, common.Inbox, 1)

	// Restoring a mail of an old database lasts, and it changes what was confirmed.
	confirmed := scope(mongoTestUser, 3)
	move(legacy, false)
	check(mongoTestUser, common.Trash, 2)
	check(mongoTestUser, common.Inbox, 2)
	empty(mongoTestUser, confirmed, common.EmptiedTrash{}, common.ErrTrashChanged)
	// So does another mail with the same number of mails.
	move(late, true)
	empty(mongoTestUser, confirmed, common.EmptiedTrash{}, common.ErrTrashChanged)
	check(mongoTestUser, common.Trash, 3)
	move(late, false)

	empty(mongoTestUser, scope(mongoTestUser, 2), common.EmptiedTrash{Deleted: 2, FilesLeft: 1}, nil)
	check(mongoTestUser, common.Trash, 0)
	check(mongoTestUser, common.Inbox, 2)
	exists("old", false)
	exists("legacy", true)
	exists("late", true)
	exists("blocked", true)

	left := func(want int64) {
		t.Helper()
		if number, err := s.db.Collection(leftAttachments).CountDocuments(t.Context(), bson.M{}); number != want || err != nil {
			t.Errorf("%d attachments left, %v, want %d", number, err, want)
		}
	}
	left(1)
	if err := errors.Join(s.removeLeftAttachments(t.Context()), os.Remove(path("blocked/x"))); err != nil {
		t.Error(err)
	}
	left(1)
	if err := s.removeLeftAttachments(t.Context()); err != nil {
		t.Error(err)
	}
	left(0)
	exists("blocked", false)
}
