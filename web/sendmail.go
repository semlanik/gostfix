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
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"gostfix/utils"
)

// Time limits of the connection to postfix.
const (
	smtpDialTimeout = 10 * time.Second
	smtpTimeout     = 2 * time.Minute // for the whole dialogue
)

// smtpAddresses are tried in this order. Users sign in at the port submission.
// Only a changed master.cf may not have it.
var smtpAddresses = []string{"127.0.0.1:587", "127.0.0.1:25"}

// outgoingMail is a mail that a user writes in the web interface.
type outgoingMail struct {
	From          string
	To, Cc, Bcc   []string
	Subject, Text string
	Date          time.Time

	MessageID string
	// The ids of the answered mail and of its conversation, empty if it's no reply.
	InReplyTo, References []string
}

// parseRecipients splits a list with commas. An address that can't be used is an
// error: the user has to know that somebody doesn't get the mail.
func parseRecipients(list string) ([]string, error) {
	var recipients []string
	for _, address := range strings.Split(list, ",") {
		address = strings.TrimSpace(address)
		if address == "" {
			continue
		}
		if utils.HasControl(address) || !utils.RegExpUtilsInstance().EmailChecker.MatchString(strings.ToLower(address)) {
			return nil, fmt.Errorf("invalid address %q", address)
		}
		recipients = append(recipients, address)
	}
	return recipients, nil
}

// recipients returns everybody who gets the mail, once.
func (m outgoingMail) recipients() []string {
	var all []string
	for _, address := range slices.Concat(m.To, m.Cc, m.Bcc) {
		if !slices.Contains(all, address) {
			all = append(all, address)
		}
	}
	return all
}

// header returns the values for mailTemplate.eml. None of them has a line break
// that isn't followed by a space, so nobody can add headers.
func (m outgoingMail) header() (any, error) {
	for _, address := range append(m.recipients(), m.From) {
		if utils.HasControl(address) {
			return nil, fmt.Errorf("invalid address %q", address)
		}
	}
	for _, id := range slices.Concat([]string{m.MessageID}, m.InReplyTo, m.References) {
		if utils.HasControl(id) {
			return nil, fmt.Errorf("invalid message id %q", id)
		}
	}
	var body bytes.Buffer
	w := quotedprintable.NewWriter(&body)
	if _, err := io.WriteString(w, m.Text); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	const newLine = ",\r\n " // lines may not have more than 998 bytes
	return &struct{ From, To, Cc, Subject, Date, Body, MessageID, InReplyTo, References string }{
		From:    m.From,
		To:      strings.Join(m.To, newLine),
		Cc:      strings.Join(m.Cc, newLine),
		Subject: encodeHeader(m.Subject),
		Date:    m.Date.Format(time.RFC1123Z),
		Body:    body.String(),

		MessageID:  m.MessageID,
		InReplyTo:  strings.Join(m.InReplyTo, "\r\n "),
		References: strings.Join(m.References, "\r\n "),
	}, nil
}

// encodeHeader returns text for a header, other characters than ASCII as RFC 2047.
func encodeHeader(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	encoded := mime.QEncoding.Encode("utf-8", text)
	if encoded == text && len(text) > 900 { // too long for one line
		encoded = strings.ReplaceAll(text, " ", "\r\n ")
	}
	return strings.ReplaceAll(encoded, "?= =?", "?=\r\n =?")
}

// dialPostfix connects to the first port that is open.
func dialPostfix() (conn net.Conn, err error) {
	for _, address := range smtpAddresses {
		conn, err = net.DialTimeout("tcp", address, smtpDialTimeout)
		if !errors.Is(err, syscall.ECONNREFUSED) {
			break
		}
	}
	return conn, err
}

// defaultSendMail gives the mail to the postfix of this machine. If a recipient is
// refused, nobody gets it: sending it again is safe then.
func defaultSendMail(host, user, token, from string, toList []string, rawMessage string) error {
	conn, err := dialPostfix()
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(smtpTimeout)); err != nil {
		return fmt.Errorf("deadline: %w", err)
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("greeting: %w", err)
	}
	defer client.Close()

	// The connection doesn't leave this machine, and the certificate may be
	// self-signed or for another name.
	if err := client.StartTLS(&tls.Config{InsecureSkipVerify: true, ServerName: host}); err != nil {
		return fmt.Errorf("starttls: %w", err)
	}
	if err := client.Auth(smtp.PlainAuth("token", user, token, host)); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	for _, to := range toList {
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("recipient %s: %w", to, err)
		}
	}

	mailWriter, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := io.WriteString(mailWriter, rawMessage); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := mailWriter.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	_ = client.Quit()
	return nil
}
