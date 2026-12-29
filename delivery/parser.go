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
	"fmt"
	"io"
	"mime"
	"net/mail"
	"strings"

	"gostfix/common"
	"gostfix/utils"
)

type parsedMessage struct {
	mail                    *common.Mail
	hasDate                 bool
	contentTransferEncoding string
	contentType             string
	body                    []byte

	previousHeader *string // that a folded line continues
	hasHeader      bool
}

// parseHeaders reads the headers and leaves the rest in body.
func parseHeaders(raw []byte) *parsedMessage {
	p := &parsedMessage{mail: common.NewMail(), contentType: "text/plain"}
	p.body = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	for len(p.body) > 0 {
		line, rest, _ := bytes.Cut(p.body, []byte("\n"))
		if p.hasHeader && len(bytes.TrimSpace(line)) == 0 {
			p.body = rest
			break
		}
		if !p.parseHeader(string(line)) {
			break // no headers, or they end without an empty line
		}
		p.body = rest
	}

	header := p.mail.Header
	header.From = decodeFrom(header.From)
	header.To = utils.DecodeHeader(header.To)
	header.Cc = utils.DecodeHeader(header.Cc)
	header.Bcc = utils.DecodeHeader(header.Bcc)
	header.Subject = utils.DecodeHeader(header.Subject)
	header.MessageId = utils.MessageID(header.MessageId)
	header.InReplyTo = utils.JoinMessageIDs(utils.MessageIDs(header.InReplyTo))
	header.References = utils.JoinMessageIDs(utils.MessageIDs(header.References))
	return p
}

var addressParser = mail.AddressParser{WordDecoder: &mime.WordDecoder{
	// Any charset is accepted, the name is decoded below.
	CharsetReader: func(_ string, input io.Reader) (io.Reader, error) { return input, nil },
}}

func decodeFrom(raw string) string {
	address, err := addressParser.Parse(raw)
	if err == nil && !strings.Contains(raw, "=?") {
		return formatFrom(address.Name, address.Address)
	}
	if several, listErr := addressParser.ParseList(raw); listErr == nil && len(several) > 1 {
		return utils.DecodeHeader(raw)
	}

	// The parser converts each word separately, leaves quoted ones encoded, and
	// refuses ',' or ':' in them. So the name is what stands before the address.
	for i := strings.LastIndex(raw, "<"); i >= 0; i = strings.LastIndex(raw[:i], "<") {
		found, foundErr := addressParser.Parse(raw[i:])
		if foundErr != nil || err == nil && found.Address != address.Address {
			continue // in a comment
		}
		if err != nil && strings.Contains(raw[:i], "<") {
			break // several addresses, one of them broken
		}
		if strings.TrimSpace(raw[:i]) != "" {
			return formatFrom(raw[:i], found.Address)
		}
	}
	if err != nil {
		// Errors aren't logged, they quote the header.
		return utils.DecodeHeader(raw)
	}
	// The name is in a comment.
	if i, j := strings.Index(raw, "("), strings.LastIndex(raw, ")"); i >= 0 && j > i {
		return formatFrom(raw[i+1:j], address.Address)
	}
	return formatFrom(address.Name, address.Address)
}

func formatFrom(rawName, address string) string {
	rawName = strings.ReplaceAll(rawName, `\"`, `"`)
	name := strings.TrimSpace(utils.DecodeHeader(rawName))
	for len(name) >= 2 && strings.HasPrefix(name, `"`) && strings.HasSuffix(name, `"`) {
		name = strings.TrimSpace(name[1 : len(name)-1])
	}
	if name == "" {
		return address
	}
	return fmt.Sprintf("\"%s\" <%s>", name, address)
}

// parseHeader tells whether the line belongs to the headers.
func (p *parsedMessage) parseHeader(line string) bool {
	header := p.mail.Header
	if capture := utils.RegExpUtilsInstance().HeaderFinder.FindStringSubmatch(line); len(capture) == 3 {
		value := strings.Trim(capture[2], " \t")
		p.previousHeader = nil
		p.hasHeader = true
		switch strings.ToLower(capture[1]) {
		case "from":
			p.previousHeader = &header.From
		case "to":
			p.previousHeader = &header.To
		case "x-original-to":
			if header.To == "" {
				p.previousHeader = &header.To
			}
		case "cc":
			p.previousHeader = &header.Cc
		case "bcc":
			p.previousHeader = &header.Bcc
		case "subject":
			p.previousHeader = &header.Subject
		case "message-id":
			p.previousHeader = &header.MessageId
		case "in-reply-to":
			p.previousHeader = &header.InReplyTo
		case "references":
			p.previousHeader = &header.References
		case "reply-to":
			p.previousHeader = &header.ReplyTo
		case "date":
			if date, err := mail.ParseDate(value); err == nil {
				header.Date = date.Unix()
				p.hasDate = true
			}
		case "content-transfer-encoding":
			p.previousHeader = &p.contentTransferEncoding
		case "content-type":
			p.previousHeader = &p.contentType
		}
		if p.previousHeader != nil {
			*p.previousHeader = value
		}
		return true
	}

	if !p.hasHeader {
		return false
	}
	capture := utils.RegExpUtilsInstance().FoldingFinder.FindStringSubmatch(line)
	if len(capture) == 2 && p.previousHeader != nil {
		text := strings.Trim(capture[1], " \t")
		// RFC 5322, the white space of a fold belongs to the value.
		if *p.previousHeader != "" && text != "" {
			*p.previousHeader += " "
		}
		*p.previousHeader += text
	}
	return len(capture) == 2
}
