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
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	template "html/template"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gostfix/common"
)

// pageSize is the number of mails on a page of the list.
const pageSize = 50

func (s *Server) handleMailbox(w http.ResponseWriter, user, email string) {
	fmt.Fprint(w, s.templater.ExecuteIndex(&struct {
		Folders template.HTML
		MailNew template.HTML
		Version template.HTML
	}{
		MailNew: template.HTML(s.templater.ExecuteNewMail("")),
		Folders: "Folders",
		Version: template.HTML(thisBuild().String()),
	}))
}

func (s *Server) handleMailboxRequest(w http.ResponseWriter, r *http.Request, user, token string, urlParts []string) {
	if user == "" {
		log.Printf("User could not be empty. Invalid usage of handleMailboxRequest")
		s.error(http.StatusUnauthorized, "Unauthorized", w)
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

	if len(urlParts) < 3 {
		s.handleMailbox(w, user, emails[mailbox])
		return
	}

	log.Printf("Handle mailbox function %s", urlParts[2])

	switch urlParts[2] {
	case "folders":
		s.handleFolders(w, user, emails[mailbox])
	case "folderStat":
		s.handleFolderStat(w, r, user, emails[mailbox])
	case "statusLine":
		s.handleStatusLine(w, user, emails[mailbox])
	case "mailList":
		s.handleMailList(w, r, user, emails[mailbox])
	case "sendNewMail":
		if r.Method != http.MethodPost {
			s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
			return
		}
		s.handleNewMail(w, r, user, token, emails[mailbox])
	case "notifierSubscribe":
		s.notifier.handleNotifierRequest(w, r, user, token, emails[mailbox])
	default:
		http.Redirect(w, r, "/m/0", http.StatusSeeOther)
	}
}

func (s *Server) handleFolders(w http.ResponseWriter, user, email string) {
	folders := s.storage.GetFolders(email)

	var stats []*common.FolderStat
	for _, folder := range folders {
		stat, _ := s.storage.GetEmailStats(user, email, folder.Name)
		stats = append(stats, stat)
	}

	out, err := json.Marshal(&struct {
		Folders []*common.Folder     `json:"folders"`
		Html    string               `json:"html"`
		Stats   []*common.FolderStat `json:"stats"`
	}{
		Folders: folders,
		Html:    s.templater.ExecuteFolders(folders),
		Stats:   stats,
	})

	if err != nil {
		s.error(http.StatusInternalServerError, "Could not fetch folder list", w)
		return
	}

	_, _ = w.Write(out)
}

func (s *Server) handleFolderStat(w http.ResponseWriter, r *http.Request, user, email string) {
	stat, err := s.storage.GetEmailStats(user, email, s.extractFolder(email, r))
	if err != nil {
		s.error(http.StatusInternalServerError, "Couldn't read mailbox stat", w)
		return
	}

	out, err := json.Marshal(stat)
	if err != nil {
		s.error(http.StatusInternalServerError, "Couldn't parse mailbox stat", w)
		return
	}

	_, _ = w.Write(out)
}

func (s *Server) handleMailList(w http.ResponseWriter, r *http.Request, user, email string) {
	folder := s.extractFolder(email, r)
	page, err := strconv.Atoi(r.FormValue("page"))
	if err != nil || page < 0 {
		page = 0
	}

	stat, err := s.storage.GetEmailStats(user, email, folder)
	if err != nil {
		s.error(http.StatusInternalServerError, "Couldn't read email database", w)
		return
	}

	// An address may ask for any page. The script asks for the last one itself
	// if there are fewer.
	page = int(min(int64(page), max(0, (int64(stat.Total)-1)/pageSize), math.MaxInt32/pageSize))
	mailList, err := s.storage.GetMailList(user, email, folder, &common.Frame{Skip: int32(pageSize * page), Limit: pageSize})
	if err != nil {
		s.error(http.StatusInternalServerError, "Couldn't read email database", w)
		return
	}

	out, err := json.Marshal(&struct {
		Total uint32 `json:"total"`
		Html  string `json:"html"`
	}{
		Total: stat.Total,
		Html:  s.templater.ExecuteMailList(mailList),
	})
	if err != nil {
		s.error(http.StatusInternalServerError, "Could not perform maillist", w)
		return
	}
	_, _ = w.Write(out)
}

func (s *Server) handleStatusLine(w http.ResponseWriter, user, email string) {
	info, err := s.storage.GetUserInfo(user)
	if err != nil {
		s.error(http.StatusInternalServerError, "Could not read user info", w)
		return
	}

	emails, err := s.storage.GetEmails(user)
	if err != nil {
		s.error(http.StatusInternalServerError, "Could not read user info", w)
		return
	}

	type EmailIndexes struct {
		Index int
		Email string
	}
	emailsIndexes := make([]EmailIndexes, 0, len(emails))
	for i, existingEmail := range emails {
		if existingEmail == email {
			continue
		}
		emailsIndexes = append(emailsIndexes, EmailIndexes{i, existingEmail})
	}

	emailHash := md5.Sum([]byte(strings.Trim(email, "\t ")))
	fmt.Fprint(w, s.templater.ExecuteStatusLine(&struct {
		Name          string
		Email         string
		EmailHash     string
		EmailsIndexes []EmailIndexes
	}{
		Name:          info.FullName,
		Email:         email,
		EmailHash:     hex.EncodeToString(emailHash[:]),
		EmailsIndexes: emailsIndexes,
	}))
}

func (s *Server) extractFolder(email string, r *http.Request) string {
	folder := r.FormValue("folder")
	folders := s.storage.GetFolders(email)
	for _, existFolder := range folders {
		if folder == existFolder.Name {
			return folder
		}
	}
	return common.Inbox
}

func (s *Server) handleNewMail(w http.ResponseWriter, r *http.Request, user, token, email string) {
	mail := outgoingMail{
		From:    email,
		Subject: r.PostFormValue("subject"),
		Text:    r.PostFormValue("body"),
		Date:    time.Now(),
	}
	var err error
	for name, list := range map[string]*[]string{"to": &mail.To, "cc": &mail.Cc, "bcc": &mail.Bcc} {
		if *list, err = parseRecipients(r.PostFormValue(name)); err != nil {
			s.error(http.StatusBadRequest, "Nothing was sent: "+err.Error(), w)
			return
		}
	}
	if len(mail.recipients()) == 0 {
		s.error(http.StatusBadRequest, "Nothing was sent: there is no recipient", w)
		return
	}
	message, err := s.templater.ExecuteMail(mail)
	if err != nil {
		log.Printf("Unable to write the mail: %v", err)
		s.error(http.StatusInternalServerError, "Unable to send message", w)
		return
	}

	sendFn := s.mailSender
	if sendFn == nil {
		sendFn = defaultSendMail
	}
	if err := sendFn(s.activeConfig().MyDomain, user, token, email, mail.recipients(), message); err != nil {
		s.error(http.StatusInternalServerError, "Unable to send message", w)
		log.Printf("Send mail failed: %s\n", err)
		return
	}

	if err := s.storage.SaveMail(email, common.Sent, &common.Mail{
		Header: &common.MailHeader{
			From:    email,
			To:      strings.Join(mail.To, ", "),
			Cc:      strings.Join(mail.Cc, ", "),
			Bcc:     strings.Join(mail.Bcc, ", "),
			Date:    mail.Date.Unix(),
			Subject: mail.Subject,
		},
		// Escaped as in all older sent mails, see mailDocument.
		Body: &common.MailBody{PlainText: html.EscapeString(mail.Text)},
	}, true); err != nil {
		log.Printf("The mail was sent, but isn't in %s: %v", common.Sent, err)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte{0})
}
