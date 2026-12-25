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

package sasl

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gostfix/auth"
	"gostfix/config"
	"gostfix/utils"

	"github.com/google/uuid"
)

// Authenticator verifies user credentials and session tokens for SASL authentication.
type Authenticator interface {
	CheckUser(user, password string) error
	Verify(user, token string) bool
}

type SaslServer struct {
	pid           int
	cuid          atomic.Int64
	authenticator Authenticator
	addr          string

	mu          sync.Mutex
	listener    net.Listener
	connections map[net.Conn]struct{}
	handlers    sync.WaitGroup
	stopped     bool
	lastErr     string
}

const (
	Version = "VERSION"
	CPid    = "CPID"
	SPid    = "SPID"
	Cuid    = "CUID"
	Cookie  = "COOKIE"
	Mech    = "MECH"
	Done    = "DONE"
	Auth    = "AUTH"
	Fail    = "FAIL"
	Cont    = "CONT"
	Ok      = "OK"
)

// Limits of a connection. Postfix keeps it open and connects again if it was closed.
const (
	maxLine      = 16 << 10
	maxRequests  = 100 // that wait for an answer of the client
	idleTimeout  = time.Hour
	writeTimeout = 10 * time.Second
)

// request is a sign-in that needs more data from the client.
type request struct {
	login   bool // mechanism LOGIN, else PLAIN
	user    string
	hasUser bool // of LOGIN
}

var (
	errInvalid = errors.New("invalid user or password")
	errBase64  = errors.New("invalid base64 data")
)

func NewSaslServer(cfg config.DatabaseConfig, listenAddr ...string) (*SaslServer, error) {
	authenticator, err := auth.NewAuthenticator(cfg)
	if err != nil {
		return nil, err
	}
	addr := ""
	if len(listenAddr) > 0 {
		addr = listenAddr[0]
	}
	return NewSaslServerWithAuth(authenticator, addr), nil
}

// NewSaslServerWithAuth constructs a SaslServer using a custom Authenticator and listen address.
func NewSaslServerWithAuth(authenticator Authenticator, addr string) *SaslServer {
	return &SaslServer{
		pid:           os.Getpid(),
		authenticator: authenticator,
		addr:          addr,
		connections:   make(map[net.Conn]struct{}),
	}
}

// handleRequest talks to one process of postfix. It may have several requests at
// once, they are told apart by their ID.
func (s *SaslServer) handleRequest(conn net.Conn, cuid int64) {
	defer conn.Close()
	reader := bufio.NewReaderSize(conn, maxLine)
	requests := map[string]*request{}
	say := func(fields ...string) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		_, err := io.WriteString(conn, strings.Join(fields, "\t")+"\n")
		return err == nil
	}

	for {
		_ = conn.SetReadDeadline(time.Now().Add(idleTimeout))
		line, err := reader.ReadSlice('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
				log.Printf("Read error %s\n", err)
			}
			return
		}
		fields := strings.Split(strings.TrimRight(string(line), "\r\n"), "\t")
		if len(fields) < 2 {
			return
		}

		ok := true
		switch fields[0] {
		case Version:
			if fields[1] != "1" {
				return
			}
			cookie := uuid.New()
			ok = say(Version, "1", "2") &&
				say(Mech, "PLAIN", "plaintext") &&
				say(Mech, "LOGIN", "plaintext") &&
				say(SPid, strconv.Itoa(s.pid)) &&
				say(Cuid, strconv.FormatInt(cuid, 10)) &&
				say(Cookie, hex.EncodeToString(cookie[:])) &&
				say(Done)
		case Auth, Cont:
			id := fields[1]
			var answer []string
			r := requests[id]
			switch {
			case fields[0] == Auth && len(requests) >= maxRequests && r == nil:
				answer = fail(id, errors.New("too many requests"))
			case fields[0] == Auth:
				r, answer = s.begin(id, fields[2:])
			case r == nil || len(fields) < 3:
				r, answer = nil, fail(id, errInvalid)
			default:
				r, answer = s.proceed(id, r, fields[2])
			}
			if r == nil {
				delete(requests, id)
			} else {
				requests[id] = r
			}
			ok = say(answer...)
		}
		if !ok {
			return
		}
	}
}

func fail(id string, err error) []string {
	return []string{Fail, id, "reason=" + err.Error()}
}

func ask(id, text string) []string {
	return []string{Cont, id, base64.StdEncoding.EncodeToString([]byte(text))}
}

// begin handles AUTH. The request is nil if the answer is the last one.
func (s *SaslServer) begin(id string, parameters []string) (*request, []string) {
	if len(parameters) == 0 {
		return nil, fail(id, errInvalid)
	}
	r := &request{}
	switch strings.ToUpper(parameters[0]) {
	case "PLAIN":
	case "LOGIN":
		r.login = true
	default:
		return nil, fail(id, errors.New("unknown mechanism"))
	}
	for _, parameter := range parameters[1:] {
		if response, ok := strings.CutPrefix(parameter, "resp="); ok {
			return s.proceed(id, r, response)
		}
	}
	if r.login {
		return r, ask(id, "Username:")
	}
	return r, ask(id, "")
}

// proceed handles data of the client.
func (s *SaslServer) proceed(id string, r *request, response string) (*request, []string) {
	if response == "=" { // empty, RFC 4954
		response = ""
	}
	data, err := base64.StdEncoding.DecodeString(response)
	if err != nil {
		return nil, fail(id, errBase64)
	}
	if r.login && !r.hasUser {
		r.user, r.hasUser = string(data), true
		return r, ask(id, "Password:")
	}

	identity, user, password := "", r.user, string(data)
	if !r.login {
		parts := strings.Split(string(data), "\x00")
		if len(parts) != 3 {
			return nil, fail(id, errInvalid)
		}
		identity, user, password = parts[0], parts[1], parts[2]
	}
	if !s.check(identity, user, password) {
		return nil, fail(id, errInvalid)
	}
	return nil, []string{Ok, id, "user=" + user}
}

// check compares a password, or the token of a session in the web interface.
func (s *SaslServer) check(identity, user, password string) bool {
	if utils.HasControl(user) { // it would add fields to the answer
		return false
	}
	if identity == "token" {
		return s.authenticator.Verify(user, password)
	}
	return s.authenticator.CheckUser(user, password) == nil
}
