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

package web

import (
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"

	"gostfix/common"
)

func (s *Server) handleMailRequest(w http.ResponseWriter, r *http.Request, user, mailId string) {
	if user == "" {
		log.Printf("User could not be empty. Invalid usage of handleMailRequest")
		s.error(http.StatusUnauthorized, "Unauthorized", w)
		return
	}

	if mailId == "" {
		s.error(http.StatusBadRequest, "Invalid mail id requested", w)
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleMailDetails(w, user, mailId)
	case http.MethodDelete:
		s.handleMailDelete(w, user, mailId)
	case http.MethodPatch:
		s.handleMailUpdate(w, r, user, mailId)
	default:
		s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
	}
}

func (s *Server) handleMailDetails(w http.ResponseWriter, user, mailId string) {
	mail, err := s.storage.ReadMail(user, mailId, s.keys.get(user))
	locked := errors.Is(err, common.ErrMailLocked)
	if err != nil && !locked {
		s.error(http.StatusInternalServerError, "Unable to read mail", w)
		return
	}

	document := mailDocument(mail)
	if locked {
		document = textDocument("This mail is encrypted. Sign in again, or enter your recovery key in the settings under Security.")
		w.Header().Set("X-Mail-Locked", "true")
	} else {
		_ = s.storage.SetRead(user, mailId, true)
	}
	fmt.Fprint(w, s.templater.ExecuteDetails(&struct {
		From        string
		To          string
		Subject     string
		Document    string // a string, so that the template escapes it
		MailId      string
		Read        bool
		Trash       bool
		Attachments []*common.AttachmentHeader
	}{
		From:     mail.Mail.Header.From,
		To:       mail.Mail.Header.To,
		Subject:  mail.Mail.Header.Subject,
		Document: document,
		MailId:   mailId,
		Read:     !locked || mail.Read,
		Trash: mail.Trash ||
			mail.Folder == common.Trash, // Legacy for old databases
		Attachments: mail.Mail.Body.Attachments,
	}))
}

// documentStart is for the frame that shows a mail. Links open in a new tab.
const documentStart = `<!DOCTYPE html><meta charset="utf-8"><base target="_blank">` +
	`<style>body{margin:12px;font-family:sans-serif;overflow-wrap:anywhere}</style>`

// mailDocument returns a page with the text of a mail. It may have scripts, only
// the sandbox of the frame in details.html makes it harmless.
func mailDocument(m *common.MailMetadata) string {
	if m.Mail.Body.RichText != "" {
		return documentStart + m.Mail.Body.RichText
	}
	text := m.Mail.Body.PlainText
	if m.Folder == common.Sent {
		text = html.UnescapeString(text) // they are stored escaped
	}
	return textDocument(text)
}

func textDocument(text string) string {
	return documentStart + `<div style="white-space:pre-wrap">` + html.EscapeString(text) + `</div>`
}

func (s *Server) handleMailUpdate(w http.ResponseWriter, r *http.Request, user, mailId string) {
	updateMap := map[string]any{}

	if r.FormValue("read") == "true" {
		updateMap["read"] = true
	} else if r.FormValue("read") == "false" {
		updateMap["read"] = false
	}

	if r.FormValue("trash") == "true" {
		updateMap["trash"] = true
	} else if r.FormValue("trash") == "false" {
		updateMap["trash"] = false
	}

	if len(updateMap) == 0 {
		s.error(http.StatusBadRequest, "Unable to process mail", w)
		return
	}

	err := s.storage.UpdateMail(user, mailId, &updateMap)
	if err != nil {
		s.error(http.StatusInternalServerError, "Unable to process mail", w)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte{})
}

func (s *Server) handleMailDelete(w http.ResponseWriter, user, mailId string) {
	log.Printf("Delete mail")
	err := s.storage.DeleteMail(user, mailId)
	if err != nil {
		s.error(http.StatusInternalServerError, "Could not delete email", w)
	}
}
