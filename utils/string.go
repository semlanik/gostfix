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

package utils

import (
	"regexp"
	"strings"
)

var (
	htmlTagRe = regexp.MustCompile(`(?i)</?html[^<>]*>`)
	bodyTagRe = regexp.MustCompile(`(?i)</?body[^<>]*>`)
)

func StartsWith(s, key string) bool {
	return strings.HasPrefix(s, key)
}

func RemoveSubString(text *string, begin string, end string) {
	if text == nil || begin == "" || end == "" {
		return
	}
	for {
		headIndex := strings.Index(*text, begin)
		if headIndex < 0 {
			return
		}
		searchStart := headIndex + len(begin)
		relEnd := strings.Index((*text)[searchStart:], end)
		if relEnd < 0 {
			return
		}
		endIndex := searchStart + relEnd + len(end)
		*text = (*text)[:headIndex] + (*text)[endIndex:]
	}
}

func SanitizeTags(text *string) {
	if text == nil {
		return
	}
	*text = htmlTagRe.ReplaceAllString(*text, "")
	*text = bodyTagRe.ReplaceAllString(*text, "")

	RemoveSubString(text, "<head", "/head>")
	RemoveSubString(text, "<style", "/style>")
}
