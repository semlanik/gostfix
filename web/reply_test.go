package web

import (
	"slices"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
)

func TestReplyHeaderAddresses(t *testing.T) {
	tests := []struct {
		header string
		want   []string
	}{
		{"bob@example.net", []string{"bob@example.net"}},
		{"\"Bob\" <bob@example.net>", []string{"bob@example.net"}},
		{"Doe, John <john@example.net>, bob@example.net", []string{"john@example.net", "bob@example.net"}},
		{"\"Doe, John\" <john@example.net>, Bob@example.net, bob@example.net", []string{"john@example.net", "Bob@example.net"}},
		{"bob@example.net (=?windows-1251?B?yOLg7Q==?=)", []string{"bob@example.net"}},
		{"Bob, Inc <bob@example.net>, carol@example.net (Carol)", []string{"bob@example.net", "carol@example.net"}},
		{"", nil},
		{"root", nil},
		{"undisclosed-recipients:;", nil},
		{"Bob <bob>", nil},
	}
	for _, test := range tests {
		if got := headerAddresses(test.header); !slices.Equal(got, test.want) {
			t.Errorf("headerAddresses(%q) = %v, want %v", test.header, got, test.want)
		}
	}
}

func TestReplyRecipients(t *testing.T) {
	own := []string{alice, "alias@example.com"}
	tests := []struct {
		name   string
		folder string
		header *common.MailHeader
		wantTo []string
		wantCc []string
	}{
		{
			name: "inbox from", folder: common.Inbox,
			header: &common.MailHeader{From: "Bob <bob@example.net>", To: alice},
			wantTo: []string{"bob@example.net"},
		},
		{
			name: "inbox reply to", folder: common.Inbox,
			header: &common.MailHeader{From: "Bob <bob@example.net>", To: alice, ReplyTo: "list@example.net"},
			wantTo: []string{"list@example.net"},
		},
		{
			name: "inbox reply all", folder: common.Inbox,
			header: &common.MailHeader{
				From: "bob@example.net", To: "Alice@example.com, carol@example.net",
				Cc: "alias@example.com, dave@example.net, BOB@example.net",
			},
			wantTo: []string{"bob@example.net"}, wantCc: []string{"carol@example.net", "dave@example.net"},
		},
		{
			name: "broken reply to", folder: common.Inbox,
			header: &common.MailHeader{From: "bob@example.net", ReplyTo: "broken"},
			wantTo: []string{"bob@example.net"},
		},
		{
			name: "sent", folder: common.Sent,
			header: &common.MailHeader{
				From: alice, To: "bob@example.net, carol@example.net",
				Cc: "dave@example.net, bob@example.net, alice@example.com",
			},
			wantTo: []string{"bob@example.net", "carol@example.net"}, wantCc: []string{"dave@example.net"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := &common.MailMetadata{Folder: test.folder, Mail: &common.Mail{Header: test.header}}
			to, cc := replyRecipients(m, own)
			if !slices.Equal(to, test.wantTo) || !slices.Equal(cc, test.wantCc) {
				t.Errorf("replyRecipients() = to %v, cc %v; want to %v, cc %v", to, cc, test.wantTo, test.wantCc)
			}
		})
	}
}

func TestReplyInGetMail(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMail(st, "m1", common.Inbox, &common.MailHeader{
		From: "bob@example.net", To: alice, Cc: "carol@example.net, alias@example.com",
	}, &common.MailBody{PlainText: "hello"})
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))

	got, err := client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bob@example.net"}; !slices.Equal(got.ReplyTo, want) {
		t.Errorf("ReplyTo = %v, want %v", got.ReplyTo, want)
	}
	if want := []string{"carol@example.net"}; !slices.Equal(got.ReplyAllCc, want) {
		t.Errorf("ReplyAllCc = %v, want %v", got.ReplyAllCc, want)
	}
	if want := "carol@example.net, alias@example.com"; got.Mail.Cc != want {
		t.Errorf("Mail.Cc = %q, want %q", got.Mail.Cc, want)
	}

	st.sealed["m1"] = true
	got, err = client.GetMail(t.Context(), &apiv1.GetMailRequest{Id: "m1"})
	if err != nil || !got.Locked || len(got.ReplyTo) != 0 || len(got.ReplyAllCc) != 0 {
		t.Errorf("locked GetMail = %v, %v", got, err)
	}
}
