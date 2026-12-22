/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package common

import (
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestNewMail(t *testing.T) {
	m := NewMail()
	if m == nil {
		t.Fatal("NewMail() returned nil")
	}
	if m.Header == nil {
		t.Fatal("NewMail().Header is nil")
	}
	if m.Body == nil {
		t.Fatal("NewMail().Body is nil")
	}
}

func TestConstants(t *testing.T) {
	if Inbox != "Inbox" || Sent != "Sent" || Trash != "Trash" || Spam != "Spam" {
		t.Errorf("unexpected folder constants: %q %q %q %q", Inbox, Sent, Trash, Spam)
	}
	if Version == "" {
		t.Error("Version should not be empty")
	}
}

func TestProtobufRoundTrip(t *testing.T) {
	orig := &Mail{
		Header: &MailHeader{
			From:    "alice@example.com",
			To:      "bob@example.com",
			Cc:      "carol@example.com",
			Bcc:     "dave@example.com",
			Date:    1700000000,
			Subject: "Hello",
		},
		Body: &MailBody{
			PlainText: "plain body",
			RichText:  "<p>rich body</p>",
			Attachments: []*AttachmentHeader{
				{Id: "att1", FileName: "doc.pdf", ContentType: "application/pdf"},
			},
		},
	}

	raw, err := proto.Marshal(orig)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}

	var decoded Mail
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}

	if !proto.Equal(orig, &decoded) {
		t.Errorf("decoded Mail differs from original:\ngot:  %v\nwant: %v", &decoded, orig)
	}
}
