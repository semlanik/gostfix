package delivery

import (
	"strings"
	"testing"
)

func TestParseReplyHeaders(t *testing.T) {
	tests := []struct {
		name        string
		headerLines []string
		messageID   string
		inReplyTo   string
		references  string
		replyTo     string
	}{
		{
			name: "all headers",
			headerLines: []string{
				"Message-ID: <c@x>",
				"In-Reply-To: <b@x>",
				"References: <a@x> <b@x>",
				"Reply-To: List <list@example.org>",
			},
			messageID:  "<c@x>",
			inReplyTo:  "<b@x>",
			references: "<a@x> <b@x>",
			replyTo:    "List <list@example.org>",
		},
		{
			name: "none of them",
		},
		{
			name: "other case",
			headerLines: []string{
				"MESSAGE-ID: <c@x>",
				"in-reply-to: <b@x>",
			},
			messageID: "<c@x>",
			inReplyTo: "<b@x>",
		},
		{
			name: "folded",
			headerLines: []string{
				"References: <a@x>",
				"\t<b@x>",
				" <c@x>",
			},
			references: "<a@x> <b@x> <c@x>",
		},
		{
			name: "folded after the colon",
			headerLines: []string{
				"Message-ID:",
				" <c@x>",
			},
			messageID: "<c@x>",
		},
		{
			name: "text around ids",
			headerLines: []string{
				"In-Reply-To: Your mail of Monday <b@x>",
			},
			inReplyTo: "<b@x>",
		},
		{
			name: "two ids in Message-ID",
			headerLines: []string{
				"Message-ID: <c@x> <d@x>",
			},
			messageID: "<c@x>",
		},
		{
			name: "a comment",
			headerLines: []string{
				"Message-ID: (by <mailer>) <real@x>",
			},
			messageID: "<real@x>",
		},
		{
			name:        "encoded Reply-To stays as it is",
			headerLines: []string{"Reply-To: =?utf-8?Q?Doe=2C_John?= <john@example.org>"},
			replyTo:     "=?utf-8?Q?Doe=2C_John?= <john@example.org>",
		},
		{
			name: "broken",
			headerLines: []string{
				"Message-ID: c@x",
				"References: <a b@x> <ä@x>",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			headerLines := append([]string{"From: bob@example.org"}, tt.headerLines...)
			raw := messageTestLines(append(headerLines, "", "body")...)
			msg, err := parseMessage(raw, messageTestEnvelope(), "", nil)
			if err != nil {
				t.Fatalf("parseMessage() error = %v", err)
			}

			if got := msg.Mail.Header.MessageId; got != tt.messageID {
				t.Errorf("MessageId = %q, want %q", got, tt.messageID)
			}
			if got := msg.Mail.Header.InReplyTo; got != tt.inReplyTo {
				t.Errorf("InReplyTo = %q, want %q", got, tt.inReplyTo)
			}
			if got := msg.Mail.Header.References; got != tt.references {
				t.Errorf("References = %q, want %q", got, tt.references)
			}
			if got := msg.Mail.Header.ReplyTo; got != tt.replyTo {
				t.Errorf("ReplyTo = %q, want %q", got, tt.replyTo)
			}
			if !strings.Contains(msg.Mail.Body.PlainText, "body") {
				t.Errorf("Body.PlainText = %q, want it to contain %q", msg.Mail.Body.PlainText, "body")
			}
		})
	}
}
