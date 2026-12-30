/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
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

package common

func NewMail() *Mail {
	return &Mail{
		Header: &MailHeader{},
		Body:   &MailBody{},
	}
}

// FoundMails is a page of the results of a search.
type FoundMails struct {
	Mails       []*MailMetadata
	Total       int  // on all pages
	HeadersOnly bool // some of the searched mails are encrypted, their texts weren't searched
}

type MailMetadata struct {
	Id     string // in the database it's an ObjectID, see decodeMail
	Email  string
	User   string
	Mail   *Mail
	Read   bool
	Folder string // where it is without the marks
	Trash  bool
	Spam   bool
}

// ShownIn returns the folder that shows the mail. A mail in the trash is only there.
func (m *MailMetadata) ShownIn() string {
	switch {
	case m.Trash:
		return Trash
	case m.Spam:
		return Spam
	}
	return m.Folder
}
