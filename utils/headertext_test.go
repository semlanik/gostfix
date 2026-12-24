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
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestDecodeHeader(t *testing.T) {
	tests := []struct{ name, value, want string }{
		{"empty", "", ""},
		{"plain", "Hello  world", "Hello  world"},
		{"plain with underscores", "my_file_name.pdf", "my_file_name.pdf"},
		{"plain UTF-8", "Grüße", "Grüße"},
		{"Q underscores", "=?UTF-8?Q?Eine_kleine_=C3=9Cberraschung?=", "Eine kleine Überraschung"},
		{"Q encoded underscore", "=?utf-8?q?my=5Ffile_name?=", "my_file name"},
		{"Q lower case hex", "=?utf-8?q?=c3=9c?=", "Ü"},
		{"Q spaces in the word", "=?us-ascii?Q?H_|_Weine der_Winzer?=", "H | Weine der Winzer"},
		{"Q broken escapes", "=?utf-8?Q?100=_=ZZ_=4?=", "100= =ZZ =4"},
		{"Q space at the end of a word", "=?UTF-8?Q?10_=E2=82=AC_?= =?UTF-8?Q?Rabatt?=", "10 € Rabatt"},
		{"B", "=?utf-8?B?0JjQstCw0L0=?=", "Иван"},
		{"B without padding", "=?utf-8?b?0JjQstCw0L0?=", "Иван"},
		{"B broken", "=?utf-8?B?a*b?=", "=?utf-8?B?a*b?="},
		{"text before a word", "Re: =?utf-8?Q?Gr=C3=BC=C3=9Fe?=", "Re: Grüße"},
		{"text after a word", "=?utf-8?Q?Gr=C3=BC=C3=9Fe?= from Bob", "Grüße from Bob"},
		{"text next to a word", `"=?utf-8?Q?Bob?="`, `"Bob"`},
		{"underscores beside a word", "a_b =?utf-8?Q?c_d?=", "a_b c d"},
		{"text between words", "=?utf-8?Q?a?= - =?utf-8?Q?b?=", "a - b"},
		{"space between words", "=?utf-8?Q?a?=  \t =?utf-8?Q?b?=", "ab"},
		{"no space between words", "=?utf-8?Q?a?==?utf-8?Q?b?=", "ab"},
		{"character split between words", "=?utf-8?Q?Gr=C3?= =?UTF-8?Q?=BC=C3=9Fe?=", "Grüße"},
		{"character split between Q and B", "=?utf-8?Q?Gr=C3?= =?utf-8?B?vA==?=", "Grü"},
		{"different charsets", "=?iso-8859-1?Q?=DC?= =?koi8-r?Q?=E9?=", "ÜИ"},
		{"iso-8859-1", "=?ISO-8859-1?Q?Lieferverz=F6gerung?=", "Lieferverzögerung"},
		{"windows-1251", "=?windows-1251?B?yOLg7Q==?=", "Иван"},
		{"iso-2022-jp", "=?ISO-2022-JP?B?GyRCRnxLXBsoQg==?=", "日本"},
		{"language", "=?utf-8*de?Q?Gr=C3=BC=C3=9Fe?=", "Grüße"},
		{"unknown charset", "=?x-unknown?Q?a_b?=", "a b"},
		{"unknown charset with bytes", "=?x-unknown?Q?=DC?=", "Ü"},
		{"wrong charset", "=?utf-8?Q?=DCber_uns?=", "Über uns"},
		{"bytes without encoding", "Best\xe4tigung", "Bestätigung"},
		{"windows-1252 without encoding", "10 \x80 \x96 Rabatt", "10 € – Rabatt"},
		{"unknown charset with windows-1252", "=?x-unknown?Q?10_=80?=", "10 €"},
		{"other names of utf-8 and ascii", "=?utf8?Q?=DC?= - =?ascii?Q?=C3=9C?= - =?US-ASCII?Q?=C3=9C?=", "Ü - Ü - Ü"},
		{"ASCII by its old name", "=?ANSI_X3.4-1968?Q?=C3=9C?=", "Ü"},
		{"UTF-8 declared as iso-8859-1", "=?iso-8859-1?Q?=C3=9C?=", "Ü"},
		{"word next to a broken word", "=?utf-8?Q?a?= =?utf-8?B?a*b?=", "a =?utf-8?B?a*b?="},
		{"same charset in another spelling", "=?utf-8*de?Q?=C3?= =?UTF-8?Q?=9C?=", "Ü"},
		{"line breaks", "=?utf-8?Q?a=0D=0ABcc:_b=0A?=", "a  Bcc: b"},
		{"unknown encoding", "=?utf-8?X?abc?=", "=?utf-8?X?abc?="},
		{"incomplete word", "=?utf-8?Q?abc", "=?utf-8?Q?abc"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeHeader(tc.value); got != tc.want {
				t.Errorf("DecodeHeader(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func FuzzDecodeHeader(f *testing.F) {
	f.Add("Re: =?utf-8?Q?Gr=C3?= =?iso-8859-1?B?/A==?= \xff\x00")
	f.Add("=?gb2312?B?xOO6w8Tj?==?hz-gb-2312?Q?~{?=")
	f.Add("=?utf-16le?Q?=0A=00=0D=D8?=")
	f.Fuzz(func(t *testing.T, value string) {
		got := DecodeHeader(value)
		if !utf8.ValidString(got) || strings.ContainsFunc(got, unicode.IsControl) {
			t.Errorf("DecodeHeader(%q) = %q", value, got)
		}
	})
}
