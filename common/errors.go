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

package common

import "errors"

// ErrMailExists is returned by a storage if the mail was stored before.
var ErrMailExists = errors.New("mail exists")

// Errors of encrypted mailboxes.
var (
	// ErrKeyChanged asks to repeat a delivery with the current key.
	ErrKeyChanged = errors.New("the encryption of the mailbox was changed")
	// ErrKeysLocked is returned if the keys need the recovery key.
	ErrKeysLocked          = errors.New("the keys of the encrypted mailboxes are locked")
	ErrMailLocked          = errors.New("the mail is encrypted and its key is locked")
	ErrEncryptionForbidden = errors.New("the administrator doesn't allow encrypted mailboxes")
	ErrWrongPassword       = errors.New("wrong password")
	ErrWrongRecoveryKey    = errors.New("wrong recovery key")
	ErrUnknownMailbox      = errors.New("the mailbox doesn't belong to the user")
	ErrMailNotFound        = errors.New("the user has no such mail")
	// ErrTrashChanged is returned if the trash has other mails than the user confirmed.
	ErrTrashChanged = errors.New("the trash was changed meanwhile")
	// ErrMailNotInTrash is returned instead of deleting a mail that was restored.
	ErrMailNotInTrash = errors.New("the mail is not in the trash")
	// ErrSearchTooLong is returned if a search didn't end in time.
	ErrSearchTooLong = errors.New("the search took too long")
	// ErrUserChanged is returned if somebody else changed the user meanwhile.
	ErrUserChanged = errors.New("the user was changed meanwhile, try again")
)

// States of the encryption of a mailbox.
const (
	EncryptionOff     = "off"
	EncryptionSealing = "sealing" // new mails are encrypted, the others will be
	EncryptionOn      = "on"
	EncryptionOpening = "opening" // new mails are readable, the others will be
)

// MailboxEncryption is the state that the settings show.
type MailboxEncryption struct {
	Email string `json:"email"`
	State string `json:"state"`
	Total int    `json:"total"`
	// Remaining mails still have to be encrypted or decrypted, Failed ones
	// couldn't be in the last run.
	Remaining int `json:"remaining"`
	Failed    int `json:"failed"`
	// Waiting tells that nothing happens until the keys are unlocked.
	Waiting bool `json:"waiting"`
}
