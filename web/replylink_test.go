package web

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/mailcrypt"

	"google.golang.org/grpc/codes"
)

func TestReplyIsLinked(t *testing.T) {
	// The first id and the newest ones stay, together 50.
	long := make([]string, 50)
	for i := range long {
		long[i] = fmt.Sprintf("<%s%d@x>", strings.Repeat("a", 100), i)
	}
	tests := []struct {
		name                          string
		messageID, references         string
		inReplyTo                     string
		wantInReplyTo, wantReferences string
		locked                        bool
	}{
		{
			name: "references and in reply to", messageID: "<c@x>", references: "<a@x> <b@x>", inReplyTo: "<b@x>",
			wantInReplyTo: "<c@x>", wantReferences: "<a@x> <b@x> <c@x>",
		},
		{
			name: "in reply to", messageID: "<c@x>", inReplyTo: "<b@x>",
			wantInReplyTo: "<c@x>", wantReferences: "<b@x> <c@x>",
		},
		{
			name: "multiple in reply to", messageID: "<c@x>", inReplyTo: "<a@x> <b@x>",
			wantInReplyTo: "<c@x>", wantReferences: "<c@x>",
		},
		{
			name: "message id only", messageID: "<c@x>",
			wantInReplyTo: "<c@x>", wantReferences: "<c@x>",
		},
		{
			name: "own id in references", messageID: "<c@x>", references: "<c@x> <a@x>",
			wantInReplyTo: "<c@x>", wantReferences: "<a@x> <c@x>",
		},
		{
			name: "long conversation", messageID: "<c@x>", references: strings.Join(long, " "),
			wantInReplyTo: "<c@x>", wantReferences: long[0] + " " + strings.Join(long[2:], " ") + " <c@x>",
		},
		{
			name: "no message id", references: "<a@x>",
		},
		{
			name: "locked", messageID: "<c@x>", references: "<a@x> <b@x>", inReplyTo: "<b@x>", locked: true,
			wantInReplyTo: "<c@x>", wantReferences: "<a@x> <b@x> <c@x>",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			sent := sender(srv, nil)
			addMail(st, "r1", common.Inbox, &common.MailHeader{
				MessageId: test.messageID, References: test.references, InReplyTo: test.inReplyTo,
			}, &common.MailBody{PlainText: "answered"})
			if test.locked {
				st.sealed["r1"] = true
			}
			_, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).SendMail(t.Context(), &apiv1.SendMailRequest{
				Mailbox: alice, To: []string{"bob@example.net"}, ReplyToId: "r1", Subject: "s", Text: "reply",
			})
			if err != nil || len(*sent) != 1 || len(st.savedMails) == 0 {
				t.Fatalf("%v, sent %v, saved %v", err, *sent, st.savedMails)
			}
			message, _ := readMessage(t, (*sent)[0].message)
			if got := message.Header.Get("In-Reply-To"); got != test.wantInReplyTo {
				t.Errorf("In-Reply-To %q, want %q", got, test.wantInReplyTo)
			}
			if got := strings.Join(strings.Fields(message.Header.Get("References")), " "); got != test.wantReferences {
				t.Errorf("References %q, want %q", got, test.wantReferences)
			}
			if test.wantInReplyTo == "" && (strings.Contains((*sent)[0].message, "In-Reply-To") || strings.Contains((*sent)[0].message, "References")) {
				t.Errorf("empty headers in %q", (*sent)[0].message)
			}
			saved := st.savedMails[len(st.savedMails)-1]
			if saved.Header.MessageId != message.Header.Get("Message-ID") {
				t.Errorf("saved Message-ID %q, sent %q", saved.Header.MessageId, message.Header.Get("Message-ID"))
			}
			if saved.Header.InReplyTo != test.wantInReplyTo || saved.Header.References != test.wantReferences {
				t.Errorf("saved links %q, %q; want %q, %q", saved.Header.InReplyTo, saved.Header.References, test.wantInReplyTo, test.wantReferences)
			}
		})
	}
}

func TestReplyWithoutMail(t *testing.T) {
	for _, id := range []string{"unknown", "m9"} {
		t.Run(id, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			if id == "m9" {
				addMailOfBob(st)
				st.mails["m9"].Mail.Header.MessageId = "<secret@x>"
			}
			sent := sender(srv, nil)
			_, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).SendMail(t.Context(), &apiv1.SendMailRequest{
				Mailbox: alice, To: []string{"bob@example.net"}, ReplyToId: id, Subject: "s", Text: "reply",
			})
			if err != nil || len(*sent) != 1 {
				t.Fatalf("%v, sent %v", err, *sent)
			}
			message, _ := readMessage(t, (*sent)[0].message)
			if got := message.Header.Get("In-Reply-To"); got != "" {
				t.Errorf("In-Reply-To %q", got)
			}
			if got := message.Header.Get("References"); got != "" {
				t.Errorf("References %q", got)
			}
		})
	}
}

type brokenStorage struct{ *fakeWebStorage }

func (brokenStorage) ReadMail(string, string, *mailcrypt.AccountKey) (*common.MailMetadata, error) {
	return nil, errors.New("db")
}

func TestReplyStorageFails(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMail(st, "m1", common.Inbox, &common.MailHeader{MessageId: "<c@x>"}, &common.MailBody{PlainText: "answered"})
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	srv.storage = brokenStorage{st}
	sent := sender(srv, nil)
	_, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: alice, To: []string{"bob@example.net"}, ReplyToId: "m1", Subject: "s", Text: "reply",
	})
	wantCode(t, err, codes.Internal, none)
	if len(*sent) != 0 || len(st.savedMails) != 0 {
		t.Fatalf("sent %v, saved %v", *sent, st.savedMails)
	}
}

func TestReplyMessageID(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for range 2 {
		_, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{
			Mailbox: alice, To: []string{"bob@example.net"}, Subject: "s", Text: "message",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(*sent) != 2 {
		t.Fatalf("sent %v", *sent)
	}
	first, _ := readMessage(t, (*sent)[0].message)
	second, _ := readMessage(t, (*sent)[1].message)
	firstID, secondID := first.Header.Get("Message-ID"), second.Header.Get("Message-ID")
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("Message-IDs %q and %q", firstID, secondID)
	}
	for _, id := range []string{firstID, secondID} {
		if !strings.HasSuffix(id, "@example.com>") {
			t.Errorf("Message-ID %q", id)
		}
	}
	if got := first.Header.Get("In-Reply-To"); got != "" {
		t.Errorf("first In-Reply-To %q", got)
	}
	if got := second.Header.Get("In-Reply-To"); got != "" {
		t.Errorf("second In-Reply-To %q", got)
	}
}
