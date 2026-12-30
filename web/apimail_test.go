package web

import (
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/mailcrypt"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

const none = apiv1.Reason_REASON_UNSPECIFIED

// addMail adds an unread mail of alice.
func addMail(st *fakeWebStorage, id, folder string, header *common.MailHeader, body *common.MailBody) *common.MailMetadata {
	m := &common.MailMetadata{Id: id, User: alice, Email: alice, Folder: folder, Mail: &common.Mail{Header: header, Body: body}}
	st.mails[id] = m
	return m
}

func addMailOfBob(st *fakeWebStorage) {
	m := addMail(st, "m9", common.Inbox, &common.MailHeader{Subject: "private"}, &common.MailBody{PlainText: "private"})
	m.User, m.Email = "bob@example.com", "bob@example.com"
}

func TestAPIGetMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if answer.PlainText != "Line 1\nLine 2" || answer.RichText != "" || answer.Locked || answer.Mail.Id != "m1" || answer.Mail.Subject != "Hello" {
		t.Errorf("%v", answer)
	}
	if !answer.Mail.Read || !st.readMarks["m1"] {
		t.Errorf("read: %v in the answer, %v in the storage", answer.Mail.Read, st.readMarks["m1"])
	}
	answer, err = client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m2"})
	if err != nil {
		t.Fatal(err)
	}
	if answer.RichText != st.mails["m2"].Mail.Body.RichText || answer.PlainText != "" {
		t.Errorf("%v", answer)
	}
}

func TestAPIGetMailLocked(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMail(st, "m3", common.Inbox, &common.MailHeader{Subject: "Readable"}, &common.MailBody{PlainText: "hidden", RichText: "hidden",
		Attachments: []*common.AttachmentHeader{{Id: "f1", FileName: "a.pdf"}}})
	st.sealed["m3"] = true
	answer, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m3"})
	if err != nil {
		t.Fatal(err)
	}
	if !answer.Locked || answer.PlainText != "" || answer.RichText != "" || answer.Mail.Subject != "Readable" || answer.Mail.Read {
		t.Errorf("%v", answer)
	}
	if a := answer.Mail.Attachments; len(a) != 1 || a[0].Id != "f1" || a[0].FileName != "a.pdf" {
		t.Errorf("attachments %v", a)
	}
	if _, ok := st.readMarks["m3"]; ok {
		t.Error("nobody could read it, but it is marked as read")
	}
	st.mails["m3"].Read = true
	answer, err = apiv1.NewMailServiceClient(aliceClient(t, srv)).GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m3"})
	if err != nil || !answer.Locked || !answer.Mail.Read {
		t.Errorf("read before: %v, %v", answer, err)
	}
}

func TestAPIGetEncryptedMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.key, st.sealed["m1"] = new(mailcrypt.AccountKey), true
	client := apiv1.NewMailServiceClient(aliceClient(t, srv)) // the login opens the keys
	answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m1"})
	if err != nil || answer.Locked || answer.PlainText != "Line 1\nLine 2" || !st.readMarks["m1"] {
		t.Errorf("%v, %v, read %v", answer, err, st.readMarks)
	}
}

func TestAPIGetMailNotFound(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMailOfBob(st)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, id := range []string{"unknown", "", "m9"} {
		_, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: id})
		wantCode(t, err, codes.NotFound, none)
	}
	if len(st.readMarks) != 0 {
		t.Errorf("read: %v", st.readMarks)
	}
}

// Sent mails are stored with escaped text.
func TestAPIGetSentMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	const stored = "A &amp; B &lt;c&gt;"
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for folder, want := range map[string]string{common.Sent: "A & B <c>", common.Inbox: stored} {
		addMail(st, "s1", folder, &common.MailHeader{}, &common.MailBody{PlainText: stored})
		answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "s1"})
		if err != nil || answer.PlainText != want {
			t.Errorf("%s: %v, %v", folder, answer, err)
		}
	}
}

func TestAPISpam(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, spam := range []bool{true, false} {
		addMail(st, "s1", common.Inbox, &common.MailHeader{}, &common.MailBody{}).Spam = spam
		answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "s1"})
		if err != nil || answer.Mail.Spam != spam || answer.Mail.Folder != common.Inbox {
			t.Errorf("%v: %v, %v", spam, answer, err)
		}
	}
}

// Only the mark tells it, whatever the folder is.
func TestAPITrash(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, trash := range []bool{true, false} {
		for _, folder := range []string{common.Inbox, common.Trash} {
			addMail(st, "t1", folder, &common.MailHeader{}, &common.MailBody{}).Trash = trash
			answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "t1"})
			if err != nil || answer.Mail.Trash != trash || answer.Mail.Folder != folder {
				t.Errorf("%s, %v: %v, %v", folder, trash, answer, err)
			}
		}
	}
}

// One such mail would make the whole list fail.
func TestAPIInvalidUTF8(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	const bad, want = "a\xffb", "a\uFFFDb"
	addMail(st, "u1", common.Inbox, &common.MailHeader{Subject: bad, From: bad, To: bad}, &common.MailBody{PlainText: bad, RichText: bad,
		Attachments: []*common.AttachmentHeader{{Id: "f1", FileName: bad, ContentType: bad}}})
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	check := func(m *apiv1.MailSummary) {
		t.Helper()
		if m.Subject != want || m.From != want || m.Sender != want || m.To != want || len(m.Attachments) != 1 || m.Attachments[0].FileName != want {
			t.Errorf("%v", m)
		}
	}
	answer, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	check(answer.Mail)
	if answer.PlainText != want || answer.RichText != want {
		t.Errorf("%q, %q", answer.PlainText, answer.RichText)
	}
	list, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: common.Inbox})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list.Mails {
		if m.Id == "u1" {
			check(m)
			return
		}
	}
	t.Error("the mail isn't in the list")
}

// Old databases may have mails without a header or body.
func TestAPIIncompleteMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMail(st, "e1", common.Inbox, nil, nil)
	st.mails["e2"] = &common.MailMetadata{Id: "e2", User: alice, Email: alice, Folder: common.Inbox}
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, id := range []string{"e1", "e2"} {
		if _, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: id}); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	if list, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: common.Inbox}); err != nil || len(list.Mails) != 4 {
		t.Errorf("%v, %v", list, err)
	}
}

func TestAPIBigMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	text := strings.Repeat("0123456789", 512<<10)
	addMail(st, "b1", common.Inbox, &common.MailHeader{}, &common.MailBody{PlainText: text})
	answer, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).GetMail(t.Context(), &apiv1.GetMailRequest{Id: "b1"})
	if err != nil || answer.PlainText != text {
		t.Errorf("gRPC: %d bytes, %v", len(answer.GetPlainText()), err)
	}
	answer = new(apiv1.GetMailResponse)
	code, _ := webCall(t, srv, loginCookies(t, srv, alice, fakePassword), apiv1.MailService_GetMail_FullMethodName, &apiv1.GetMailRequest{Id: "b1"}, answer)
	if code != "0" || answer.PlainText != text {
		t.Errorf("gRPC-Web: %d bytes, %s", len(answer.PlainText), code)
	}
}

func TestAPIUpdateMail(t *testing.T) {
	yes, no := proto.Bool(true), proto.Bool(false)
	for name, test := range map[string]struct {
		request *apiv1.UpdateMailRequest
		want    map[string]any
	}{
		"unread":  {&apiv1.UpdateMailRequest{Id: "m1", Read: no}, map[string]any{"read": false}},
		"trash":   {&apiv1.UpdateMailRequest{Id: "m1", Trash: yes}, map[string]any{"trash": true}},
		"both":    {&apiv1.UpdateMailRequest{Id: "m1", Read: yes, Trash: no}, map[string]any{"read": true, "trash": false}},
		"spam":    {&apiv1.UpdateMailRequest{Id: "m1", Spam: yes}, map[string]any{"spam": true}},
		"no spam": {&apiv1.UpdateMailRequest{Id: "m1", Spam: no}, map[string]any{"spam": false}},
		"nothing": {&apiv1.UpdateMailRequest{Id: "m1"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			_, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).UpdateMail(t.Context(), test.request)
			if test.want == nil {
				wantCode(t, err, codes.InvalidArgument, none)
				if st.updatedMap != nil {
					t.Errorf("changed: %v", st.updatedMap)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, ok := st.updatedMap.(*map[string]any)
			if !ok || len(*got) != len(test.want) {
				t.Fatalf("changed: %v", st.updatedMap)
			}
			for key, value := range test.want {
				if (*got)[key] != value {
					t.Errorf("changed: %v", *got)
				}
			}
		})
	}
	srv, st, _, _, _ := newTestServer(t, false)
	addMailOfBob(st)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, id := range []string{"unknown", "", "m9"} {
		_, err := client.UpdateMail(t.Context(), &apiv1.UpdateMailRequest{Id: id, Read: yes})
		wantCode(t, err, codes.NotFound, none)
	}
}

func TestAPIDeleteMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMailOfBob(st)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, id := range []string{"unknown", "", "m9"} {
		_, err := client.DeleteMail(t.Context(), &apiv1.DeleteMailRequest{Id: id})
		wantCode(t, err, codes.NotFound, none)
	}
	_, err := client.DeleteMail(t.Context(), &apiv1.DeleteMailRequest{Id: "m1"})
	wantCode(t, err, codes.FailedPrecondition, apiv1.Reason_REASON_TRASH_CHANGED)
	if len(st.deletedIDs) != 0 {
		t.Errorf("deleted: %v", st.deletedIDs)
	}
	st.mails["m1"].Trash = true
	if _, err := client.DeleteMail(t.Context(), &apiv1.DeleteMailRequest{Id: "m1"}); err != nil || len(st.deletedIDs) != 1 || st.deletedIDs[0] != "m1" {
		t.Errorf("deleted: %v, %v", st.deletedIDs, err)
	}
}
