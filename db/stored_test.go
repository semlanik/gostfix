package db

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"gostfix/common"
	"gostfix/internal/mongotest"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// storedFile has what gostfix wrote with version 1 of the driver, BSON as hex.
// Databases are full of it, and an older gostfix has to read what this one
// writes: it only may change together with build.DataFormat and a migration.
// New fields need neither, an older gostfix ignores them.
const storedFile = "testdata/stored.json"

// oldMailsFile has the mails from before the headers for replies were stored.
const oldMailsFile = "testdata/stored-before-replies.json"

func readStored(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]string
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	return stored
}

func storedMails() map[string]*common.Mail {
	header := &common.MailHeader{From: "Bob <bob@example.com>", To: "alice@example.com", Cc: "c@example.com", Date: 1700000000, Subject: "Привет"}
	return map[string]*common.Mail{
		"mail": {Header: header, Body: &common.MailBody{PlainText: "text", RichText: "<p>text</p>"}},
		"mail with attachment": {Header: header, Body: &common.MailBody{PlainText: "text", Attachments: []*common.AttachmentHeader{
			{Id: "0123456789abcdef0123456789abcdef", FileName: "имя.pdf", ContentType: "application/pdf"}}}},
		"reply": {Header: &common.MailHeader{From: "bob@example.com", MessageId: "<c@example.com>", InReplyTo: "<b@example.com>",
			References: "<a@example.com> <b@example.com>", ReplyTo: "list@example.com"}, Body: &common.MailBody{PlainText: "text"}},
		"empty mail": {Header: &common.MailHeader{}, Body: &common.MailBody{}},
	}
}

func storedValues() map[string]any {
	key := mailcrypt.MailboxKey{ID: "key", Public: []byte{1, 2, 3}, Private: []byte{4, 5}}
	return map[string]any{
		"sealed": &sealedTexts{Key: "key", Texts: []byte{0, 255, 1}},
		"texts":  &mailTexts{Plain: "text", Rich: "<p>text</p>"},
		"marker": &marker{Format: 3, Migrating: 4},
		"account": &account{User: "alice@example.com", Password: "hash", Keys: &accountKeys{
			Revision:  "revision",
			Password:  mailcrypt.PasswordLock{Salt: []byte{7}, Time: 3, Memory: 65536, Threads: 4, Data: []byte{8, 9}},
			Recovery:  []byte{10},
			Mailboxes: []mailboxKey{{MailboxKey: key, Email: "alice@example.com", State: common.EncryptionOn}},
		}},
		"account without keys": &account{User: "bob@example.com", Password: "hash"},
		// Written as bson.M, whose order isn't fixed.
		"addresses": &bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "email", Value: bson.A{"alice@example.com", "info@example.com"}}},
		"addresses, one can't send": &bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "email", Value: bson.A{"alice@example.com", "info@example.com"}},
			{Key: "receiveOnly", Value: bson.A{"info@example.com"}}},
		"sessions": &bson.D{{Key: "user", Value: "alice@example.com"}, {Key: "token", Value: bson.A{
			bson.D{{Key: "token", Value: "token"}, {Key: "expire", Value: int64(1700000000)}}}}},
	}
}

func TestStoredFormat(t *testing.T) {
	got := map[string]string{}
	for name, value := range storedValues() {
		data, err := bson.Marshal(value)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got[name] = hex.EncodeToString(data)
	}
	id, err := bson.ObjectIDFromHex("0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	mt := mongotest.New(t)
	mt.Run("mails", func(mt *mongotest.T) {
		for name, mail := range storedMails() {
			mt.AddMockResponses(
				mongotest.CursorResponse("gostfix.emails", bson.D{{Key: "user", Value: "alice@example.com"}}),
				mongotest.CursorResponse("gostfix.users"),
				mongotest.SuccessResponse())
			mt.ClearEvents()
			// The counters can't be read any more, that isn't an error of the mail.
			if err := NewStorageForTesting(mt.DB).insertMail(context.Background(), id, "alice@example.com", common.Inbox, mail, true, nil); err != nil {
				mt.Fatalf("%s: %v", name, err)
			}
			for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
				if event.CommandName == "insert" {
					got[name] = hex.EncodeToString(event.Command.Lookup("documents", "0").Value)
				}
			}
		}
	})

	if os.Getenv("GOSTFIX_WRITE_STORED") != "" {
		data, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(storedFile, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := readStored(t, storedFile)
	if len(got) != len(want) {
		t.Errorf("%d documents, want %d", len(got), len(want))
	}
	for name, stored := range want {
		if got[name] != stored {
			a, _ := hex.DecodeString(got[name])
			b, _ := hex.DecodeString(stored)
			t.Errorf("%s is stored as\n%s, before\n%s", name, bson.Raw(a), bson.Raw(b))
		}
	}

	// What is there already is read as it was written.
	for name, value := range storedValues() {
		data, _ := hex.DecodeString(want[name])
		read := reflect.New(reflect.TypeOf(value).Elem()).Interface()
		if err := bson.Unmarshal(data, read); err != nil || !reflect.DeepEqual(read, value) {
			t.Errorf("%s is read as %+v, %v", name, read, err)
		}
	}
	mt.Run("reading mails", func(mt *mongotest.T) {
		type stored struct{ name, data string }
		var all []stored
		for name := range storedMails() {
			all = append(all, stored{name, want[name]})
		}
		for name, data := range readStored(t, oldMailsFile) {
			all = append(all, stored{name, data})
		}
		for _, one := range all {
			name, mail := one.name, storedMails()[one.name]
			data, _ := hex.DecodeString(one.data)
			var document bson.D
			if err := bson.Unmarshal(data, &document); err != nil {
				mt.Fatal(err)
			}
			mt.AddMockResponses(mongotest.CursorResponse("gostfix.mb", document))
			read, err := NewStorageForTesting(mt.DB).GetMail("alice@example.com", id.Hex())
			if err != nil {
				mt.Errorf("%s: %v", name, err)
				continue
			}
			if read.Id != id.Hex() || read.Email != "alice@example.com" || read.Folder != common.Inbox || !read.Read || read.Trash || read.Spam {
				mt.Errorf("%s is read as %+v", name, read)
			}
			if read.Mail.Header.String() != mail.Header.String() || read.Mail.Body.String() != mail.Body.String() {
				mt.Errorf("%s is read as %v", name, read.Mail)
			}
		}
	})
}
