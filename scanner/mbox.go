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

package scanner

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"time"

	"gostfix/delivery"
)

type mboxMessage struct {
	raw      []byte
	envelope delivery.Envelope
}

var (
	separator = regexp.MustCompile(`(?m)^From[ \t]`)
	// escapedSeparator matches the lines that the transport has escaped.
	escapedSeparator = regexp.MustCompile(`(?m)^>(>*From(?:\s|$))`)
)

// readMbox splits a mailbox file into its messages. Text before the first
// separator is a message, too: whatever is in the file is somebody's mail.
func readMbox(r io.Reader, recipient string) ([]mboxMessage, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var starts []int
	for _, match := range separator.FindAllIndex(data, -1) {
		starts = append(starts, match[0])
	}
	if len(starts) == 0 || starts[0] != 0 {
		starts = append([]int{0}, starts...)
	}

	var messages []mboxMessage
	for i, start := range starts {
		end := len(data)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		record := data[start:end]
		if len(bytes.TrimSpace(record)) == 0 {
			continue
		}
		// The ID is the one of the bytes in the file, two mails with equal text
		// differ in the time of the separator or in their headers.
		m := mboxMessage{raw: record, envelope: delivery.Envelope{ID: delivery.MessageID(recipient, record), Recipient: recipient, Received: time.Now()}}
		if separator.Match(record[:min(5, len(record))]) {
			line, rest, _ := bytes.Cut(record, []byte("\n"))
			m.raw = rest
			m.envelope.Sender, m.envelope.Received = parseSeparator(string(line), m.envelope.Received)
		}
		if escapedSeparator.Match(m.raw) {
			m.raw = escapedSeparator.ReplaceAll(m.raw, []byte("$1"))
		}
		messages = append(messages, m)
	}
	return messages, nil
}

// parseSeparator reads "From sender Mon Jan  1 10:00:00 2024", in local time.
func parseSeparator(line string, now time.Time) (sender string, received time.Time) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", now
	}
	received, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(fields[2:], " "), time.Local)
	if err != nil {
		return fields[1], now
	}
	return fields[1], received
}
