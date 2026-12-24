/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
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

package utils

import (
	"encoding/base64"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	utf "golang.org/x/text/encoding/unicode"
)

var headerWordRE = regexp.MustCompile(`=\?([^?\s]+)\?([bBqQ])\?([^?]*)\?=`)

// DecodeHeader returns the readable text of an unfolded header value, with the
// encoded words of RFC 2047 decoded. The result is always valid UTF-8 in one line.
func DecodeHeader(value string) string {
	matches := headerWordRE.FindAllStringSubmatchIndex(value, -1)
	var out strings.Builder
	var pending []byte
	pendingCharset := ""
	havePending := false
	last := 0

	flush := func() {
		if havePending {
			out.WriteString(convert(pendingCharset, pending))
			pending = nil
			havePending = false
		}
	}

	for _, match := range matches {
		start, end := match[0], match[1]
		charset := value[match[2]:match[3]]
		charset, _, _ = strings.Cut(charset, "*")
		data, ok := decodeWord(value[match[4]:match[5]], value[match[6]:match[7]])
		if !ok {
			// A broken word is ordinary text, including its surrounding space.
			flush()
			out.WriteString(validText(value[last:start]))
			out.WriteString(validText(value[start:end]))
			last = end
			continue
		}

		gap := value[last:start]
		last = end
		neighbours := havePending && strings.TrimSpace(gap) == ""
		// Joined as bytes: senders split characters between words.
		if !neighbours || !strings.EqualFold(pendingCharset, charset) {
			flush()
		}
		if !neighbours {
			out.WriteString(validText(gap))
		}
		pending = append(pending, data...)
		pendingCharset, havePending = charset, true
	}

	flush()
	out.WriteString(validText(value[last:]))
	result := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, out.String())
	return strings.TrimSpace(result)
}

func decodeWord(encoding, text string) ([]byte, bool) {
	if encoding == "b" || encoding == "B" {
		data, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(text, "="))
		if err != nil {
			return nil, false
		}
		return data, true
	}

	data := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '_':
			data = append(data, ' ')
		case '=':
			if i+2 < len(text) {
				hi, hiOK := hexDigit(text[i+1])
				lo, loOK := hexDigit(text[i+2])
				if hiOK && loOK {
					data = append(data, hi<<4|lo)
					i += 2
					continue
				}
			}
			data = append(data, '=')
		default:
			data = append(data, text[i])
		}
	}
	return data, true
}

func hexDigit(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func convert(charset string, data []byte) string {
	encoding, err := htmlindex.Get(charset)
	if err != nil {
		return validText(string(data))
	}
	// ASCII is windows-1252 there. Many senders declare it for UTF-8.
	if encoding == utf.UTF8 || encoding == charmap.Windows1252 {
		return validText(string(data))
	}
	text, err := encoding.NewDecoder().Bytes(data)
	if err != nil {
		return validText(string(data))
	}
	return validText(string(text))
}

func validText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	text, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	return text
}
