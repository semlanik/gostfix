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

package web

import (
	"strings"
	"testing"

	"gostfix/common"
)

func TestSenderName(t *testing.T) {
	for from, want := range map[string]string{
		"Bob <bob@example.net>":     "Bob",
		`"Bob, B." <b@example.net>`: "Bob, B.",
		"bob@example.net":           "bob@example.net",
		`"" <bob@example.net>`:      `"" <bob@example.net>`,
		`" " <bob@example.net>`:     `" " <bob@example.net>`,
		"not an address":            "not an address",
		"":                          "",
	} {
		if got := senderName(from); got != want {
			t.Errorf("%q: %q, want %q", from, got, want)
		}
	}
	for name, want := range map[string]string{"alice": "A", "яна": "Я", "": ""} {
		if got := initial(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

// The list shows only the name, the address has to stay visible somewhere.
func TestMailListPage(t *testing.T) {
	templater, err := NewTemplater("templates", ".")
	if err != nil {
		t.Fatal(err)
	}
	if page := templater.ExecuteMailList([]*common.MailMetadata{}); !strings.Contains(page, "Folder is empty") {
		t.Errorf("empty folder:\n%s", page)
	}
	page := templater.ExecuteMailList([]*common.MailMetadata{{Id: "a1", Mail: &common.Mail{
		Header: &common.MailHeader{From: "<b>Bob</b> <bob@example.net>"}, Body: &common.MailBody{}}}})
	if strings.Contains(page, "Folder is empty") || strings.Contains(page, "<b>") || !strings.Contains(page, "bob@example.net") || !strings.Contains(page, "(no subject)") {
		t.Errorf("one mail:\n%s", page)
	}
}
