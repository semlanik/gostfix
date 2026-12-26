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
	"fmt"
	template "html/template"
	"net/http"
	"strconv"
)

// pageSize is the number of mails on a page of the list.
const pageSize = 50

// handleMailboxRequest sends the page of a mailbox, its script gets the mails from the API.
func (s *Server) handleMailboxRequest(w http.ResponseWriter, r *http.Request, user string, urlParts []string) {
	if len(urlParts) > 2 {
		s.error(http.StatusNotFound, "There is no such page", w)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
		return
	}
	emails, err := s.storage.GetEmails(user)
	if err != nil || len(emails) == 0 {
		s.error(http.StatusInternalServerError, "Unable to access mailbox", w)
		return
	}
	if len(urlParts) < 2 {
		http.Redirect(w, r, "/m/0", http.StatusSeeOther)
		return
	}
	mailbox, err := strconv.Atoi(urlParts[1])
	if err != nil || mailbox < 0 || len(emails) <= mailbox {
		http.Redirect(w, r, "/m/0", http.StatusSeeOther)
		return
	}
	fmt.Fprint(w, s.templater.ExecuteIndex(&struct{ MailNew, Version template.HTML }{
		MailNew: template.HTML(s.templater.ExecuteNewMail("")),
		Version: template.HTML(thisBuild().String()),
	}))
}
