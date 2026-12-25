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
	template "html/template"
	"log"
	"net/http"

	"gostfix/common"
	"gostfix/internal/build"
	"gostfix/utils"
)

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.activeConfig().RegistrationEnabled {
		s.error(http.StatusNotImplemented, "Registration is disabled on this server", w)
		return
	}

	// Check if user already logged in and entered register page accidentally
	if s.authenticator.Verify(s.extractAuth(w, r)) {
		http.Redirect(w, r, "/m/0", http.StatusSeeOther)
		return
	}

	switch r.Method {
	case http.MethodGet:
		fmt.Fprint(w, s.templater.ExecuteRegister(&struct {
			Version string
			Domain  string
		}{build.Version, s.activeConfig().MyDomain}))
		return
	case http.MethodPost:
		user := r.PostFormValue("user")
		password := r.PostFormValue("password")
		fullName := r.PostFormValue("fullName")
		if !utils.ValidPassword(password) {
			s.error(http.StatusBadRequest, passwordRule, w)
			return
		}
		ok, email := s.checkEmail(user)
		if !ok || len(fullName) >= 128 || !utils.RegExpUtilsInstance().FullNameChecker.MatchString(fullName) {
			s.error(http.StatusBadRequest, "The name can't be used", w)
			return
		}
		if err := s.storage.AddUser(email, password, fullName); err != nil {
			log.Println(err.Error())
			s.error(http.StatusInternalServerError, "Unable to create user", w)
			return
		}

		if s.scanner != nil {
			s.scanner.Reconfigure()
		}
		token, _ := s.authenticator.Login(email, password)
		s.login(email, token, w, r)
	default:
		s.error(http.StatusMethodNotAllowed, "Method not allowed", w)
	}
}

// passwordRule describes utils.ValidPassword.
var passwordRule = fmt.Sprintf("A password needs %d to %d characters, some count as more than one", utils.MinPassword, utils.MaxPassword)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Check if user already logged in and entered login page accidentally
		if s.authenticator.Verify(s.extractAuth(w, r)) {
			http.Redirect(w, r, "/m/0", http.StatusSeeOther)
			return
		}
	case http.MethodPost:
		// Check passed in form login/password pair first
		user := r.PostFormValue("user")
		password := r.PostFormValue("password")
		token, ok := s.authenticator.Login(user, password)
		if ok {
			s.unlockKeys(user, token, password)
			s.login(user, token, w, r)
			return
		}
	}

	var signupTemplate template.HTML
	if s.activeConfig().RegistrationEnabled {
		signupTemplate = template.HTML(s.templater.ExecuteSignup(""))
	}

	// Otherwise make sure user logged out and show login page
	s.logout(w, r)
	fmt.Fprint(w, s.templater.ExecuteLogin(&struct {
		Version string
		Signup  template.HTML
	}{build.Version, signupTemplate}))
}

// unlockKeys never prevents a login: without the keys only encrypted mails stay
// closed, and the settings accept the recovery key.
func (s *Server) unlockKeys(user, token, password string) {
	key, err := s.storage.OpenKeys(user, password)
	if err != nil {
		log.Printf("The keys of encrypted mailboxes stay locked: %v", err)
	}
	if errors.Is(err, common.ErrKeysLocked) {
		s.keys.lock(user) // of an older session
	}
	s.keys.put(user, token, key)
	s.storage.ResumeConversions(user, key)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.logout(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleCheckEmail(w http.ResponseWriter, r *http.Request) {
	// Only the page for the registration needs it, others would find out who has a
	// mailbox here.
	if !s.activeConfig().RegistrationEnabled {
		s.error(http.StatusNotImplemented, "Registration is disabled on this server", w)
		return
	}
	if ok, _ := s.checkEmail(r.FormValue("user")); ok {
		_, _ = w.Write([]byte{0})
		return
	}
	s.error(http.StatusNotAcceptable, "Email exists", w)
}

// checkEmail tells whether somebody may register the name.
func (s *Server) checkEmail(user string) (bool, string) {
	email := user + "@" + s.activeConfig().MyDomain
	return utils.ValidLocalPart(user) && utils.ValidMailbox(email) && !s.storage.CheckEmailExists(email), email
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	user, token := s.extractAuth(w, r)
	if user != "" && token != "" {
		if err := s.authenticator.Logout(user, token); err != nil {
			log.Printf("Unable to end the session: %v", err)
		}
		s.endSession(user, token)
	}
	s.saveSession(w, r, "", "")
}

func (s *Server) login(user, token string, w http.ResponseWriter, r *http.Request) {
	s.saveSession(w, r, user, token)
	http.Redirect(w, r, "/m/0", http.StatusSeeOther)
}
