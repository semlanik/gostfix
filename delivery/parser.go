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
	"encoding/base64"
	"fmt"
	"io"
	"mime/quotedprintable"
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

	// Errors aren't logged, they quote the header.
	if address, err := mail.ParseAddress(p.mail.Header.From); err == nil {
		p.mail.Header.From = address.Address
		if len(address.Name) > 0 {
			p.mail.Header.From = fmt.Sprintf("\"%s\" <%s>", address.Name, address.Address)
		}
	}
	return p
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
			value = decodeEncoded(value)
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
		*p.previousHeader += decodeEncoded(strings.Trim(capture[1], " \t"))
	}
	return len(capture) == 2
}

func decodeEncoded(dataEncoded string) string {
	dataParts := utils.RegExpUtilsInstance().EncodedStringFinder.FindAllString(dataEncoded, -1)
	if len(dataParts) == 0 {
		return dataEncoded
	}

	var decodedBuffer []byte
	for _, headerPart := range dataParts {
		headerPart = headerPart[2 : len(headerPart)-2]
		headerPartParts := strings.Split(headerPart, "?")
		if len(headerPartParts) == 3 {
			switch strings.ToLower(headerPartParts[1]) {
			case "b":
				decodedBase64, err := base64.StdEncoding.DecodeString(headerPartParts[2])
				if err == nil {
					decodedBuffer = append(decodedBuffer, decodedBase64...)
				}
			case "q":
				// RFC 2047 Q-encoding treats '_' as space
				qText := strings.ReplaceAll(headerPartParts[2], "_", " ")
				decodedQuotedPrintable, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(qText)))
				if err == nil {
					decodedBuffer = append(decodedBuffer, decodedQuotedPrintable...)
				}
			}
		}
	}

	if len(decodedBuffer) > 0 {
		return string(decodedBuffer)
	}
	return dataEncoded
}
