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

package setup

import (
	"crypto/rand"
	"crypto/subtle"
	"log"
	"net/http"
	"strings"

	"gostfix/config"

	"github.com/gorilla/sessions"
)

const setupSessionCookie = "gostfix_setup_session"

type Setup struct {
	cfg          *config.GostfixConfig
	sessionStore *sessions.CookieStore
}

func NewSetup(cfg ...*config.GostfixConfig) *Setup {
	key := make([]byte, 32)
	_, _ = rand.Read(key)

	var c *config.GostfixConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}

	return &Setup{
		cfg:          c,
		sessionStore: sessions.NewCookieStore(key),
	}
}

func (s *Setup) activeConfig() *config.GostfixConfig {
	if s.cfg != nil {
		return s.cfg
	}
	return config.ConfigInstance()
}

func (s *Setup) Run() {
	cfg := s.activeConfig()
	if !cfg.SetupEnabled {
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/", s)
	log.Fatal(http.ListenAndServe(":"+cfg.WebPort, mux))
}

func (s *Setup) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	urlParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(urlParts) == 0 || urlParts[0] == "" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Gostfix Setup"))
		return
	}

	if !s.checkPassword(w, r) {
		http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
		return
	}

	switch urlParts[0] {
	case "config":
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("Setup config not implemented"))
	case "save":
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("Setup save not implemented"))
	case "recovery":
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("Setup recovery not implemented"))
	case "admin":
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("Setup admin not implemented"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Setup) checkPassword(w http.ResponseWriter, r *http.Request) bool {
	var setupPassword string
	switch r.Method {
	case http.MethodGet:
		session, err := s.sessionStore.Get(r, setupSessionCookie)
		if err != nil {
			log.Printf("Unable to read setup session %s\n", err)
			return false
		}
		setupPassword, _ = session.Values["setupPassword"].(string)
	case http.MethodPost:
		setupPassword = r.FormValue("setupPassword")
		if subtle.ConstantTimeCompare([]byte(setupPassword), []byte(s.activeConfig().SetupPassword)) == 1 {
			if session, err := s.sessionStore.Get(r, setupSessionCookie); err == nil {
				session.Values["setupPassword"] = setupPassword
				_ = session.Save(r, w)
			}
			return true
		}
		return false
	default:
		return false
	}

	expected := s.activeConfig().SetupPassword
	return expected != "" && subtle.ConstantTimeCompare([]byte(setupPassword), []byte(expected)) == 1
}
