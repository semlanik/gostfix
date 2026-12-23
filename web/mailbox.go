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
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	template "html/template"
	"log"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"gostfix/common"
	"gostfix/utils"
)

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

func (s *Server) handleMailboxRequest(w http.ResponseWriter, r *http.Request, user string, urlParts []string) {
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
		http.Redirect(w, r, "/m/0", http.StatusTemporaryRedirect)
		return
	}

	mailbox, err := strconv.Atoi(urlParts[1])
	if err != nil || mailbox < 0 || len(emails) <= mailbox {
		http.Redirect(w, r, "/m/0", http.StatusTemporaryRedirect)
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
		s.handleNewMail(w, r, user, emails[mailbox])
	case "notifierSubscribe":
		s.notifier.handleNotifierRequest(w, r, emails[mailbox])
	default:
		http.Redirect(w, r, "/m/0", http.StatusTemporaryRedirect)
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

	mailList, err := s.storage.GetMailList(user, email, folder, &common.Frame{Skip: int32(50 * page), Limit: 50})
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

func defaultSendMail(host, user, token, from string, toList []string, rawMessage string) error {
	server := host + ":25"
	smtpAuth := smtp.PlainAuth("token", user, token, host)

	tlsconfig := &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         host,
	}

	client, err := smtp.Dial(server)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer client.Close()

	if err := client.StartTLS(tlsconfig); err != nil {
		return fmt.Errorf("starttls: %w", err)
	}

	if err := client.Auth(smtpAuth); err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	if err := client.Mail(from); err != nil {
		return fmt.Errorf("mail: %w", err)
	}

	for _, to := range toList {
		if err := client.Rcpt(to); err != nil {
			log.Println(err)
			continue
		}
	}

	mailWriter, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}

	if _, err := mailWriter.Write([]byte(rawMessage)); err != nil {
		return fmt.Errorf("write: %w", err)
	}

	if err := mailWriter.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}

	_ = client.Quit()
	return nil
}

func (s *Server) handleNewMail(w http.ResponseWriter, r *http.Request, user, email string) {
	rawMail := &common.Mail{
		Header: &common.MailHeader{
			From:    email,
			To:      r.FormValue("to"),
			Cc:      r.FormValue("cc"),
			Bcc:     r.FormValue("bcc"),
			Date:    time.Now().Unix(),
			Subject: r.FormValue("subject"),
		},
		Body: &common.MailBody{
			PlainText: html.EscapeString(r.FormValue("body")),
		},
	}

	resultEmail := s.templater.ExecuteMail(&struct {
		From    string
		Subject string
		Date    template.HTML
		To      string
		Body    template.HTML
	}{
		From:    rawMail.Header.From,
		To:      rawMail.Header.To,
		Subject: rawMail.Header.Subject,
		Date:    template.HTML(time.Unix(rawMail.Header.Date, 0).Format(time.RFC1123Z)),
		Body:    template.HTML(rawMail.Body.PlainText),
	})

	host := s.activeConfig().MyDomain
	_, token := s.extractAuth(w, r)

	var recipients []string
	for _, to := range strings.Split(rawMail.Header.To, ",") {
		to = strings.TrimSpace(to)
		if !utils.RegExpUtilsInstance().EmailChecker.MatchString(to) {
			log.Println("Skip email " + to)
			continue
		}
		recipients = append(recipients, to)
	}

	sendFn := s.mailSender
	if sendFn == nil {
		sendFn = defaultSendMail
	}
	if err := sendFn(host, user, token, email, recipients, resultEmail); err != nil {
		s.error(http.StatusInternalServerError, "Unable to send message", w)
		log.Printf("Send mail failed: %s\n", err)
		return
	}

	_ = s.storage.SaveMail(email, common.Sent, rawMail, true)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte{0})
}
