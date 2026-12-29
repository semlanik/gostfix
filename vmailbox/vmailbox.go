/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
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

package vmailbox

// NoSender is the owner of an address that can only receive. Nobody has this login,
// so postfix refuses every sender with the address.
const NoSender = "-"

type VMailboxUtil interface {
	Open(mailbox string) error
	// Add sets the login of the owner as the value: postfix compares it with the
	// login of whoever sends with this address, see smtpd_sender_login_maps.
	Add(email, owner string) error
	Remove(email string) error
	// ReadAll returns the owners by address.
	ReadAll() (map[string]string, error)
	// Sync makes the map the same as what owners returns, and tells how many entries
	// were wrong. An error of owners changes nothing.
	Sync(owners func() (map[string]string, error)) (corrected int, err error)
	Close() error
}
