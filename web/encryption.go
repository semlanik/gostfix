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

package web

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"gostfix/common"
	"gostfix/mailcrypt"
)

func (s *Server) handleEncryption(w http.ResponseWriter, r *http.Request, user, token string) {
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		s.handleEncryptionGet(w, user)
	case http.MethodPost:
		s.handleEncryptionPost(w, r, user, token)
	default:
		s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
	}
}

func (s *Server) handleEncryptionGet(w http.ResponseWriter, user string) {
	mailboxes, err := s.storage.Encryption(user)
	if err != nil {
		log.Printf("Unable to obtain the encryption settings: %v", err)
		s.error(http.StatusInternalServerError, "Unable to obtain the encryption settings", w)
		return
	}
	if mailboxes == nil {
		mailboxes = []common.MailboxEncryption{}
	}

	locked := false
	if s.keys.get(user) == nil {
		for _, mailbox := range mailboxes {
			if mailbox.State != common.EncryptionOff {
				locked = true
				break
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&struct {
		Allowed   bool                       `json:"allowed"`
		Locked    bool                       `json:"locked"`
		Mailboxes []common.MailboxEncryption `json:"mailboxes"`
	}{
		Allowed:   !s.activeConfig().EncryptionForbidden,
		Locked:    locked,
		Mailboxes: mailboxes,
	})
}

func (s *Server) handleEncryptionPost(w http.ResponseWriter, r *http.Request, user, token string) {
	// Only from the body: addresses with a password would be in the logs of proxies.
	password := r.PostFormValue("password")
	mailbox := r.PostFormValue("mailbox")
	recoveryKey := r.PostFormValue("recoveryKey")

	var recovery string
	var key *mailcrypt.AccountKey
	var err error

	switch r.PostFormValue("action") {
	case "on", "off":
		recovery, key, err = s.storage.SetEncryption(user, password, mailbox, r.PostFormValue("action") == "on")
		if err == nil {
			if key == nil { // turned off without the keys
				s.keys.lock(user)
			}
			s.keys.put(user, token, key)
		}
	case "recovery":
		recovery, err = s.storage.NewRecoveryKey(user, password)
	case "unlock":
		key, err = s.storage.RecoverKeys(user, password, recoveryKey)
		if err == nil {
			s.keys.put(user, token, key)
			s.storage.ResumeConversions(user, key)
		}
	default:
		s.error(http.StatusBadRequest, "Unknown action", w)
		return
	}

	if err != nil {
		if errors.Is(err, common.ErrKeysLocked) {
			s.keys.lock(user)
		}
		s.encryptionError(err, w)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&struct {
		RecoveryKey string `json:"recoveryKey"`
	}{RecoveryKey: recovery})
}

func (s *Server) encryptionError(err error, w http.ResponseWriter) {
	switch {
	case errors.Is(err, common.ErrWrongPassword):
		s.error(http.StatusUnauthorized, "Password entered is invalid", w)
	case errors.Is(err, common.ErrEncryptionForbidden):
		s.error(http.StatusForbidden, "The administrator doesn't allow encrypted mailboxes", w)
	case errors.Is(err, common.ErrKeysLocked):
		s.error(http.StatusConflict, "The keys are locked, enter your recovery key first", w)
	case errors.Is(err, common.ErrUserChanged):
		s.error(http.StatusConflict, "Your account was changed meanwhile, try again", w)
	case errors.Is(err, common.ErrWrongRecoveryKey):
		s.error(http.StatusBadRequest, "The recovery key is wrong", w)
	case errors.Is(err, common.ErrUnknownMailbox):
		s.error(http.StatusBadRequest, "Unknown mailbox", w)
	default:
		log.Printf("Unable to change the encryption: %v", err)
		s.error(http.StatusInternalServerError, "Unable to change the encryption", w)
	}
}
