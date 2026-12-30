package db

import (
	"context"
	"errors"
	"slices"
	"testing"

	"gostfix/common"
	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestSearchMails(t *testing.T) {
	mt := mongotest.New(t)
	ns := "gostfix." + qualifiedMailCollection("alice@example.com")
	mail := func(id bson.ObjectID, subject string) bson.D {
		return bson.D{{Key: "_id", Value: id}, {Key: "mail", Value: bson.D{{Key: "header", Value: bson.D{{Key: "subject", Value: subject}}}}}}
	}

	mt.Run("a page after the last one, in the order of the search", func(mt *mongotest.T) {
		a, b, c := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
		mt.AddMockResponses(
			mongotest.CursorResponse(ns, bson.D{{Key: "_id", Value: a}}, bson.D{{Key: "_id", Value: b}}, bson.D{{Key: "_id", Value: c}}, bson.D{{Key: "_id", Value: bson.NewObjectID()}}),
			mongotest.CursorResponse(ns, mail(c, "third")), // the fourth was deleted meanwhile
			mongotest.CursorResponse(ns))
		found, err := NewStorageForTesting(mt.DB).SearchMails(context.Background(), "alice@example.com", "alice@example.com", common.Inbox, false, []string{"x"}, 9, 2)
		if err != nil || found.Total != 4 || found.HeadersOnly || len(found.Mails) != 1 || found.Mails[0].Mail.Header.Subject != "third" {
			mt.Fatalf("SearchMails = %+v, %v", found, err)
		}
	})

	mt.Run("the database answers in another order", func(mt *mongotest.T) {
		a, b := bson.NewObjectID(), bson.NewObjectID()
		mt.AddMockResponses(
			mongotest.CursorResponse(ns, bson.D{{Key: "_id", Value: a}}, bson.D{{Key: "_id", Value: b}}),
			mongotest.CursorResponse(ns, mail(b, "second"), mail(a, "first")),
			mongotest.CursorResponse(ns))
		found, err := NewStorageForTesting(mt.DB).SearchMails(context.Background(), "alice@example.com", "alice@example.com", common.Inbox, false, []string{"x"}, 0, 2)
		if err != nil || len(found.Mails) != 2 || found.Mails[0].Mail.Header.Subject != "first" || found.Mails[1].Mail.Header.Subject != "second" {
			mt.Fatalf("SearchMails = %+v, %v", found, err)
		}
	})

	mt.Run("it takes too long", func(mt *mongotest.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 0)
		defer cancel()
		_, err := NewStorageForTesting(mt.DB).SearchMails(ctx, "alice@example.com", "alice@example.com", common.Inbox, false, []string{"x"}, 0, 2)
		if !errors.Is(err, common.ErrSearchTooLong) {
			mt.Errorf("error %v", err)
		}
	})
}

// TestSearchWithMongoDB needs a real server, only that knows its regular expressions.
func TestSearchWithMongoDB(t *testing.T) {
	const other = "alice2@example.com"
	type fields struct{ email, folder, from, to, cc, subject, text, rich string }
	var mails []storedMail
	names := map[string]string{} // by id
	add := func(name string, trash bool, f fields) {
		m := storedMail{ID: bson.NewObjectID(), Email: mongoTestUser, Folder: common.Inbox, Trash: trash, Mail: &common.Mail{
			// The first ones are the newest.
			Header: &common.MailHeader{From: f.from, To: f.to, Cc: f.cc, Subject: f.subject, Date: int64(1700000000 - len(mails))},
			Body:   &common.MailBody{PlainText: f.text, RichText: f.rich},
		}}
		if f.email != "" {
			m.Email = f.email
		}
		if f.folder != "" {
			m.Folder = f.folder
		}
		names[m.ID.Hex()] = name
		mails = append(mails, m)
	}
	add("invoice", false, fields{from: "Anna <anna@example.net>", to: "alice@example.com", cc: "carol@example.org", subject: "Invoice for May", text: "Please pay\n100 (one hundred) euros"})
	add("russian", false, fields{from: "Борис", subject: "Привет", text: "Как дела"})
	add("special", false, fields{subject: "a.c* [x]", text: `50% \d $1 don't & <b>`})
	add("sent", false, fields{folder: common.Sent, subject: "Re: Invoice", text: "Bread &amp; butter, don&#39;t"})
	add("spam", false, fields{subject: "cheap invoice"})
	mails[len(mails)-1].Spam = true
	add("trash", true, fields{subject: "old invoice"})
	add("spam in the trash", true, fields{subject: "worst invoice"})
	mails[len(mails)-1].Spam = true
	add("other", false, fields{email: other, subject: "invoice"})
	add("html", false, fields{subject: "page", rich: "<p>invoice</p>"})
	add("abc", false, fields{subject: "abc"})

	s := mongoStorage(t, mails, func(bson.Raw) {})
	if err := s.EnsureIndexes(context.Background()); err != nil {
		t.Fatal(err)
	}
	search := func(folder string, all bool, words ...string) *common.FoundMails {
		t.Helper()
		found, err := s.SearchMails(context.Background(), mongoTestUser, mongoTestUser, folder, all, words, 0, 50)
		if err != nil {
			t.Fatalf("%q: %v", words, err)
		}
		return found
	}
	for _, tt := range []struct {
		folder string
		all    bool
		words  []string
		want   []string
	}{
		{common.Inbox, false, []string{"invoice"}, []string{"invoice"}},
		{common.Inbox, false, []string{"INVO"}, []string{"invoice"}},
		{common.Inbox, false, []string{"anna@", "hundred", "may", "carol", "alice@"}, []string{"invoice"}},
		{common.Inbox, false, []string{"anna", "bob"}, nil},
		{common.Inbox, false, []string{"приВЕТ", "ДЕЛА"}, []string{"russian"}},
		{common.Inbox, false, []string{"a.c"}, []string{"special"}},
		{common.Inbox, false, []string{"c*", "[x]", `\d`, "$1", "50%"}, []string{"special"}},
		{common.Inbox, false, []string{"(one"}, []string{"invoice"}},
		{common.Inbox, false, []string{"don't", "&", "<b>"}, []string{"special"}},
		{common.Sent, false, []string{"&", "don't"}, []string{"sent"}},
		{common.Trash, false, []string{"invoice"}, []string{"trash", "spam in the trash"}},
		{common.Spam, false, []string{"invoice"}, []string{"spam"}},
		{common.Inbox, true, []string{"invoice"}, []string{"invoice", "sent", "spam"}},
		{common.Trash, true, []string{"invoice"}, []string{"invoice", "sent", "spam"}},
	} {
		found := search(tt.folder, tt.all, tt.words...)
		var got []string
		for _, m := range found.Mails {
			got = append(got, names[m.Id])
			if m.Mail.Body.PlainText != "" || m.Mail.Body.RichText != "" {
				t.Error("the results have the texts of the mails")
			}
		}
		if !slices.Equal(got, tt.want) || found.Total != len(tt.want) || found.HeadersOnly {
			t.Errorf("%s %v %q: %v of %d, headers only: %v, want %v", tt.folder, tt.all, tt.words, got, found.Total, found.HeadersOnly, tt.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.SearchMails(ctx, mongoTestUser, mongoTestUser, common.Inbox, false, []string{"x"}, 0, 50); !errors.Is(err, context.Canceled) {
		t.Errorf("the user left: %v", err)
	}
}

func TestSearchPagesWithMongoDB(t *testing.T) {
	mails := randomMails(7, 1000, 100, 3)
	s := mongoStorage(t, mails, func(bson.Raw) {})
	want := 0
	for _, m := range mails {
		if m.Email == mongoTestUser && !m.Trash {
			want++
		}
	}
	seen := map[string]bool{}
	last := int64(1 << 40)
	pages := (want + 49) / 50
	for page := range pages {
		found, err := s.SearchMails(context.Background(), mongoTestUser, mongoTestUser, common.Inbox, true, []string{"bob"}, page, 50)
		if err != nil || found.Total != want {
			t.Fatalf("page %d: %+v, %v, want %d", page, found, err, want)
		}
		for _, m := range found.Mails {
			if seen[m.Id] || m.Mail.Header.Date > last {
				t.Fatalf("page %d: %s is there twice or in the wrong order", page, m.Id)
			}
			seen[m.Id], last = true, m.Mail.Header.Date
		}
	}
	if len(seen) != want {
		t.Errorf("%d mails on the pages, want %d", len(seen), want)
	}
	found, err := s.SearchMails(context.Background(), mongoTestUser, mongoTestUser, common.Inbox, true, []string{"bob"}, pages+5, 50)
	if err != nil || len(found.Mails) == 0 || !seen[found.Mails[0].Id] {
		t.Errorf("after the last page: %+v, %v", found, err)
	}
}

// Encrypted mails are only found by their headers, even while the keys are open.
func TestSearchEncryptedMails(t *testing.T) {
	c := newCryptTest(t)
	c.deliver(cryptUser, "readable")
	c.set(cryptMailbox, true)
	c.deliver(cryptMailbox, "encrypted")
	for _, tt := range []struct {
		email, word string
		total       int
		headersOnly bool
	}{
		{cryptUser, secretText, 1, false},
		{cryptMailbox, secretText, 0, true},
		{cryptMailbox, "subject", 1, true},
		{cryptMailbox, "bob@example.net", 1, true},
	} {
		for _, all := range []bool{false, true} {
			found, err := c.s.SearchMails(context.Background(), cryptUser, tt.email, common.Inbox, all, []string{tt.word}, 0, 50)
			if err != nil || found.Total != tt.total || found.HeadersOnly != tt.headersOnly {
				t.Errorf("%s in %s, all: %v: %+v, %v", tt.word, tt.email, all, found, err)
			}
		}
	}
	if found, err := c.s.SearchMails(context.Background(), cryptUser, cryptMailbox, common.Sent, false, []string{"subject"}, 0, 50); err != nil || found.HeadersOnly {
		t.Errorf("the folder has no encrypted mails: %+v, %v", found, err)
	}
}
