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
	"errors"
	"fmt"
	"log"
	"net/http"

	"gostfix/auth"
	"gostfix/common"
	"gostfix/utils"
)

func (s *Server) handleSecureZone(w http.ResponseWriter, r *http.Request, user string) {
	if user == "" {
		log.Printf("User could not be empty. Invalid usage of handleSecureZone")
		s.error(http.StatusUnauthorized, "Unauthorized", w)
		return
	}

	ok, err := s.authenticator.CheckPrivileges(user, auth.AdminPrivilege)
	if err != nil {
		log.Printf("Unable to fetch privileges %s for user %s", err, user)
	}

	if !ok {
		s.error(http.StatusUnauthorized, "Administrator permissions required", w)
		return
	}
	s.error(http.StatusNotImplemented, "Admin panel is not implemented", w)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request, user, token string) {
	if user == "" {
		log.Printf("User could not be empty. Invalid usage of handleSettings")
		s.error(http.StatusUnauthorized, "Unauthorized", w)
		return
	}

	switch r.Method {
	case http.MethodGet:
		info, err := s.storage.GetUserInfo(user)
		if err != nil {
			s.error(http.StatusInternalServerError, "Unable to obtain user information", w)
			return
		}
		fmt.Fprint(w, s.templater.ExecuteSettings(&struct {
			Version  string
			FullName string
		}{thisBuild().String(), info.FullName}))
	case http.MethodPatch:
		s.handleSettingsUpdate(w, r, user, token)
	default:
		s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
	}
}

func (s *Server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request, user, token string) {
	oldPassword := r.PostFormValue("oldPassword")
	password := r.PostFormValue("password")
	fullName := r.PostFormValue("fullName")

	if password != "" && !utils.ValidPassword(password) {
		s.error(http.StatusBadRequest, passwordRule, w)
		return
	}

	// It checks the old password.
	err := s.storage.ChangeUser(user, oldPassword, password, fullName)
	if errors.Is(err, common.ErrWrongPassword) {
		s.error(http.StatusUnauthorized, "Password entered is invalid", w)
		return
	}
	if err != nil {
		log.Println(err.Error())
		s.error(http.StatusInternalServerError, "Unable to update user data", w)
		return
	}
	if password != "" {
		// Somebody else may be signed in, that is a reason for a new password.
		err := s.authenticator.LogoutOthers(user, token)
		s.keys.removeOthers(user, token)
		s.notifier.closeOthers(user, token)
		if err != nil {
			log.Printf("Unable to end the other sessions: %v", err)
			s.error(http.StatusInternalServerError, "The password was changed, but other sessions couldn't be signed out", w)
			return
		}
	}
	_, _ = w.Write([]byte{0})
}
