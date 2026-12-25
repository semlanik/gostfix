/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package delivery

import (
	"strings"
	"testing"

	"gostfix/common"
)

func TestParseHeadersText(t *testing.T) {
	subject := func(h *common.MailHeader) string { return h.Subject }
	from := func(h *common.MailHeader) string { return h.From }
	to := func(h *common.MailHeader) string { return h.To }
	tests := []struct {
		name, raw string
		field     func(*common.MailHeader) string
		want      string
	}{
		{"subject", "Subject: =?utf-8?Q?a_b?=", subject, "a b"},
		{"plain subject with underscores", "Subject: my_file_name.pdf", subject, "my_file_name.pdf"},
		{"subject with text and word", "Subject: Re: =?utf-8?Q?Gr=C3=BC=C3=9Fe?=", subject, "Re: Grüße"},
		{"subject in another charset", "Subject: =?iso-8859-1?Q?Verz=F6gerung?=", subject, "Verzögerung"},
		{"folded words", "Subject: =?utf-8?Q?a_?=\r\n =?utf-8?Q?b?=", subject, "a b"},
		{"character split at the fold", "Subject: =?utf-8?Q?Gr=C3?=\r\n =?utf-8?Q?=BC=C3=9Fe?=", subject, "Grüße"},
		{"folded text", "Subject: one\r\n two\r\n\tthree", subject, "one two three"},
		{"folded word and text", "Subject: =?utf-8?Q?Jubil=C3=A4um?=\r\n mit Angeboten", subject, "Jubiläum mit Angeboten"},
		{"text only in the folded line", "Subject:\r\n =?utf-8?Q?a_b?=", subject, "a b"},
		{"fold of an ignored header", "Subject: a\r\nX-Other: b\r\n c", subject, "a"},

		{"address", "From: bob@example.org", from, "bob@example.org"},
		{"address in brackets", "From: <bob@example.org>", from, "bob@example.org"},
		{"plain name", "From: Bob Smith <bob@example.org>", from, `"Bob Smith" <bob@example.org>`},
		{"name in a comment", "From: bob@example.org (Bob Smith)", from, `"Bob Smith" <bob@example.org>`},
		{"encoded name", "From: =?utf-8?Q?J=C3=B6rg_M?= <bob@example.org>", from, `"Jörg M" <bob@example.org>`},
		{"quoted encoded name", `From: "=?utf-8?B?0JjQstCw0L0=?=" <bob@example.org>`, from, `"Иван" <bob@example.org>`},
		{"encoded name with quotes", "From: =?utf-8?Q?=22Bob,_Inc=22?= <bob@example.org>", from, `"Bob, Inc" <bob@example.org>`},
		{"name in another charset", "From: =?windows-1251?B?yOLg7Q==?= <bob@example.org>", from, `"Иван" <bob@example.org>`},
		{"name of word and text", "From: =?utf-8?Q?Enlisted=20?=Community <bob@example.org>", from, `"Enlisted Community" <bob@example.org>`},
		{"name split between words", "From: =?utf-8?Q?J=C3?=\r\n =?utf-8?Q?=B6rg?= <bob@example.org>", from, `"Jörg" <bob@example.org>`},
		{"address in the folded line", "From: =?utf-8?Q?J=C3=B6rg?=\r\n <bob_b@example.org>", from, `"Jörg" <bob_b@example.org>`},
		{"brackets in the encoded name", "From: =?utf-8?Q?eve=40example.org_=3Ceve=3E?= <bob@example.org>", from, `"eve@example.org <eve>" <bob@example.org>`},
		{"encoded name in a comment", "From: bob@example.org (=?windows-1251?B?yOLg7Q==?=)", from, `"Иван" <bob@example.org>`},
		{"encoded comment after brackets", "From: <bob@example.org> (=?utf-8?Q?J=C3=B6rg?=)", from, `"Jörg" <bob@example.org>`},
		{"brackets in a comment", "From: =?utf-8?Q?J=C3=B6rg?= <bob@example.org> (<info>)", from, `"Jörg" <bob@example.org>`},
		{"comma in the word", "From: =?utf-8?Q?Bob,_Inc?= <bob@example.org>", from, `"Bob, Inc" <bob@example.org>`},
		{"colon in the word", "From: =?utf-8?Q?Support:_News?= <bob@example.org>", from, `"Support: News" <bob@example.org>`},
		{"quotes inside the name", "From: =?utf-8?Q?Bob_=22Boss=22?= <bob@example.org>", from, `"Bob "Boss"" <bob@example.org>`},
		{"escaped quotes", `From: "\"=?utf-8?B?0JjQstCw0L0=?=\"" <bob@example.org>`, from, `"Иван" <bob@example.org>`},
		{"empty name", `From: "  " <bob@example.org>`, from, "bob@example.org"},
		{"several addresses", "From: Alice <a@example.org>, =?utf-8?Q?J=C3=B6rg?= <b@example.org>", from, "Alice <a@example.org>, Jörg <b@example.org>"},
		{"several addresses, one without brackets", "From: a@example.org, Bob <b@example.org>", from, "a@example.org, Bob <b@example.org>"},
		{"several addresses with a comma in a word", "From: Alice <a@example.org>, =?utf-8?Q?Bob,_Inc?= <b@example.org>", from, "Alice <a@example.org>, Bob, Inc <b@example.org>"},
		{"space in the brackets", "From: =?windows-1251?B?yOLg7Q==?= < bob@example.org> (info)", from, `"Иван" <bob@example.org>`},
		{"quoted address", `From: =?windows-1251?B?yOLg7Q==?= <"bob"@example.org>`, from, `"Иван" <bob@example.org>`},
		{"no address", "From: =?utf-8?Q?J=C3=B6rg_M?=", from, "Jörg M"},

		{"receiver", "To: =?utf-8?Q?Alexey=20E?= <a_b@example.com>", to, "Alexey E <a_b@example.com>"},
		{"folded receivers", "To: a@example.com,\r\n =?utf-8?Q?J=C3=B6rg?= <b@example.com>", to, "a@example.com, Jörg <b@example.com>"},
		{"original receiver", "X-Original-To: a_b@example.com", to, "a_b@example.com"},
		{"cc", "Cc: =?utf-8?Q?J=C3=B6rg?= <b@example.com>", func(h *common.MailHeader) string { return h.Cc }, "Jörg <b@example.com>"},
		{"bcc", "Bcc: =?utf-8?Q?J=C3=B6rg?= <b@example.com>", func(h *common.MailHeader) string { return h.Bcc }, "Jörg <b@example.com>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed := parseHeaders([]byte(tc.raw + "\r\n\r\nbody"))
			if got := tc.field(parsed.mail.Header); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if string(parsed.body) != "body" {
				t.Errorf("body = %q", parsed.body)
			}
		})
	}
}

func TestParseMessageFoldedContentType(t *testing.T) {
	raw := strings.Replace(string(messageTestMultipart("file.txt")), `multipart/mixed; boundary="x"`, "multipart/mixed;\r\n\tcharset=utf-8;\r\n boundary=\"x\"", 1)
	if got, want := parseHeaders([]byte(raw)).contentType, `multipart/mixed; charset=utf-8; boundary="x"`; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}
	msg, err := parseMessage([]byte(raw), messageTestEnvelope(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := msg.Mail.Body.PlainText; text != "hello body" {
		t.Errorf("PlainText = %q", text)
	}
	if len(msg.Mail.Body.Attachments) != 1 {
		t.Errorf("%d attachments, want 1", len(msg.Mail.Body.Attachments))
	}
}
