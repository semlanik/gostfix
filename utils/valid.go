/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package utils

import (
	"regexp"
	"strings"
	"unicode"
)

// Limits of new passwords in bytes. bcrypt refuses longer ones.
const (
	MinPassword = 8
	MaxPassword = 72
)

const maxAddress = 254 // RFC 5321

var localPart = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9_-])?$`)

// ValidLocalPart tells whether somebody may register this name.
func ValidLocalPart(name string) bool {
	return localPart.MatchString(name) && !strings.Contains(name, "..")
}

// ValidMailbox tells whether a mailbox may be created for the address. The
// checker of addresses accepts more: names with a slash or a tab are dangerous
// as file names and in the protocol of postfix.
func ValidMailbox(address string) bool {
	return len(address) <= maxAddress && !HasControl(address) && !strings.ContainsAny(address, "/\\\" ") &&
		RegExpUtilsInstance().EmailChecker.MatchString(address)
}

// ValidPassword is only for new passwords.
func ValidPassword(password string) bool {
	return len(password) >= MinPassword && len(password) <= MaxPassword
}

// HasControl tells whether there are control characters, for example line breaks.
func HasControl(text string) bool {
	return strings.ContainsFunc(text, unicode.IsControl)
}
