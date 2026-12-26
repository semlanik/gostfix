/*
 * MIT License
 *
 * Copyright (c) 2022 Alexey Edelev <semlanik@gmail.com>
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
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gostfix/common"
	"gostfix/mailcrypt"
	"gostfix/utils"

	"github.com/jhillyerd/enmime/v2"
)

// maxTextSize keeps mails below the limit of MongoDB, 16 MB for a document.
// Postfix accepts larger messages.
const maxTextSize = 12 << 20

// message is a mail that is ready to be stored.
type message struct {
	ID   string // see MessageID
	Mail *common.Mail

	written []string // ids of the attachments
}

// Envelope is what the message itself may lack, and its ID. Without ID it's
// the one of the message.
type Envelope struct {
	ID, Sender, Recipient string
	Received              time.Time
}

// MessageID returns 24 hex digits that are the same whenever the same message
// is delivered to recipient again, in any case.
func MessageID(recipient string, raw []byte) string {
	hash := sha256.New()
	hash.Write([]byte(strings.ToLower(recipient) + "\x00"))
	hash.Write(raw)
	return hex.EncodeToString(hash.Sum(nil)[:12])
}

// parseMessage parses a single message, without the separators and escapes of a
// mailbox file. It never refuses one: missing headers are taken from env, and
// an unreadable body becomes plain text. The only errors are those of writing
// the attachments, then none of its files stay. With a key they are encrypted. The
// mail must not be stored yet: files with its names are overwritten.
func parseMessage(raw []byte, env Envelope, attachmentsPath string, key *mailcrypt.MailboxKey) (message, error) {
	if env.ID == "" {
		env.ID = MessageID(env.Recipient, raw)
	}
	parsed := parseHeaders(raw)
	header := parsed.mail.Header
	if header.From == "" {
		header.From = env.Sender
	}
	if header.To == "" {
		header.To = env.Recipient
	}
	if !parsed.hasDate {
		header.Date = env.Received.Unix()
	}

	m := message{ID: env.ID, Mail: parsed.mail}
	body, attachments := parsed.parseBody()
	parsed.mail.Body = body
	if attachmentsPath == "" {
		return m, nil
	}
	if err := m.writeAttachments(attachments, attachmentsPath, key); err != nil {
		m.discard(attachmentsPath)
		return message{}, err
	}
	return m, nil
}

// discard removes the attachments in both forms: files that an earlier attempt
// left may be in the other one.
func (m message) discard(attachmentsPath string) {
	for _, name := range m.written {
		_ = os.Remove(filepath.Join(attachmentsPath, name))
		_ = os.Remove(filepath.Join(attachmentsPath, mailcrypt.FileName(name, true)))
	}
}

type attachment struct {
	fileName, contentType string
	content               []byte
}

// writeAttachments returns when the files would survive a power failure. With a
// key the readable contents never reach the disk.
func (m *message) writeAttachments(attachments []attachment, dir string, key *mailcrypt.MailboxKey) error {
	for i, a := range attachments {
		// The same names in every attempt: repeating a delivery leaves no copies.
		hash := sha256.Sum256(fmt.Appendf(nil, "%s/%d", m.ID, i))
		name := hex.EncodeToString(hash[:16])
		content := a.content
		if key != nil {
			var err error
			if content, err = key.Seal(mailcrypt.AttachmentOf(name), content); err != nil {
				return fmt.Errorf("unable to encrypt attachment: %w", err)
			}
		}
		m.written = append(m.written, name)
		if err := utils.WriteDurable(filepath.Join(dir, mailcrypt.FileName(name, key != nil)), content); err != nil {
			return fmt.Errorf("unable to write attachment: %w", err)
		}
		// Left by an attempt before the encryption was turned on or off.
		if err := os.Remove(filepath.Join(dir, mailcrypt.FileName(name, key == nil))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("unable to remove old attachment: %w", err)
		}
		m.Mail.Body.Attachments = append(m.Mail.Body.Attachments, &common.AttachmentHeader{
			Id:          name,
			FileName:    a.fileName,
			ContentType: a.contentType,
		})
	}
	if len(m.written) == 0 {
		return nil
	}
	return utils.SyncDirectory(dir)
}

// parseBody returns the texts and attachments of the message.
func (p *parsedMessage) parseBody() (*common.MailBody, []attachment) {
	// Only the headers that enmime needs, it's strict with others.
	var raw bytes.Buffer
	raw.Grow(len(p.body) + 256)
	if p.contentTransferEncoding != "" {
		raw.WriteString("Content-Transfer-Encoding: " + p.contentTransferEncoding + "\n")
	}
	raw.WriteString("Content-Type: " + p.contentType + "\n\n")
	raw.Write(p.body)

	body := &common.MailBody{}
	var attachments []attachment
	if envelope, err := enmime.ReadEnvelope(&raw); err == nil {
		body.PlainText, body.RichText = envelope.Text, envelope.HTML
		for _, a := range envelope.Attachments {
			attachments = append(attachments, attachment{a.FileName, a.ContentType, a.Content})
		}
	}
	if body.PlainText == "" && body.RichText == "" && len(attachments) == 0 {
		body.PlainText = string(p.body)
	}

	if len(body.PlainText)+len(body.RichText) > maxTextSize {
		if body.PlainText != "" {
			attachments = append(attachments, attachment{"message.txt", "text/plain; charset=utf-8", []byte(body.PlainText)})
		}
		if body.RichText != "" {
			attachments = append(attachments, attachment{"message.html", "text/html; charset=utf-8", []byte(body.RichText)})
		}
		body.PlainText, body.RichText = "The text of this message is very long, it's attached as a file.", ""
	}
	return body, attachments
}
