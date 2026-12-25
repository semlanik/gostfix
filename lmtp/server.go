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

// Package lmtp receives mail from postfix and stores it before it is confirmed.
package lmtp

import (
	"context"
	"io"
	"log"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"gostfix/delivery"

	"github.com/emersion/go-smtp"
)

const (
	connectionTimeout = 5 * time.Minute
	stopTimeout       = 5 * time.Second
	cancelTimeout     = time.Second // docker kills the container 10 s after the signal
)

// The answers never have the reason, postfix writes them to its log. Only the
// first one is permanent: postfix repeats the delivery after the others.
var (
	errUnknownRecipient = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 1, 1}, Message: "Unknown recipient"}
	errTemporary        = &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 0}, Message: "The mail can't be stored now"}
	errStopping         = &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 2}, Message: "The server is stopping"}
)

// Server is the delivery.Receiver that postfix delivers to with LMTP.
type Server struct {
	inbox *delivery.Inbox
	addr  string
	smtp  *smtp.Server

	ctx    context.Context // of all deliveries
	cancel context.CancelFunc

	stopOnce sync.Once
	stopped  chan struct{} // closed at the end of Stop

	mu         sync.Mutex
	listener   net.Listener
	stopping   bool
	deliveries int
	idle       chan struct{} // closed when the last delivery ends while stopping
	lastErr    string
}

const (
	// Postfix sends the other recipients again after this many.
	maxRecipients   = 1000
	leastMaxMessage = 64 << 20
)

// MaxMessage returns the limit for a server behind a postfix with this
// message_size_limit, where 0 is no limit. A mail has more headers here than
// postfix counted, and refusing it would send it back to the sender.
func MaxMessage(postfixLimit int64) int64 {
	if postfixLimit <= 0 {
		return 0
	}
	if postfixLimit > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return max(2*postfixLimit, leastMaxMessage)
}

// NewServer creates a server that listens on addr. hostname is only its name in
// the protocol. See MaxMessage for maxMessage.
func NewServer(inbox *delivery.Inbox, addr, hostname string, maxMessage int64) *Server {
	s := &Server{
		inbox:   inbox,
		addr:    addr,
		stopped: make(chan struct{}),
		idle:    make(chan struct{}),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.smtp = smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
		return &session{server: s}, nil
	}))
	s.smtp.LMTP = true
	s.smtp.Domain = hostname
	s.smtp.ErrorLog = logger{}
	s.smtp.ReadTimeout = connectionTimeout
	s.smtp.WriteTimeout = connectionTimeout
	s.smtp.MaxRecipients = maxRecipients
	s.smtp.MaxMessageBytes = maxMessage
	// Postfix has accepted the message already, so nothing in it is refused.
	s.smtp.MaxLineLength = 0
	s.smtp.EnableSMTPUTF8 = true
	return s
}

func (s *Server) ServiceName() string { return "LMTP Server" }

// Reconfigure has nothing to do, the database is asked for every recipient.
func (s *Server) Reconfigure() {}

// Run returns after Stop, or if the server can't listen.
func (s *Server) Run() {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		s.setError(err)
		return
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		_ = listener.Close()
		return
	}
	s.listener = listener
	s.mu.Unlock()
	log.Printf("LMTP server listens on %s", listener.Addr())

	err = s.smtp.Serve(listener)

	s.mu.Lock()
	s.listener = nil
	stopping := s.stopping
	s.mu.Unlock()
	if !stopping {
		s.setError(err)
		return
	}
	<-s.stopped // the storage is needed until the last delivery ends
}

// Stop waits a moment for running deliveries. Postfix repeats those that didn't
// get an answer.
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		defer close(s.stopped)
		s.mu.Lock()
		s.stopping = true
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.deliveries == 0 {
			close(s.idle)
		}
		s.mu.Unlock()

		if !s.waitIdle(stopTimeout) {
			s.cancel()
			s.waitIdle(cancelTimeout)
		}
		s.cancel()
		// Not Shutdown, it waits for the idle connections that postfix keeps.
		_ = s.smtp.Close()
	})
}

func (s *Server) waitIdle(timeout time.Duration) bool {
	select {
	case <-s.idle:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (s *Server) Error() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

func (s *Server) setError(err error) {
	if err == nil {
		return
	}
	log.Printf("LMTP server: %v", err)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err.Error()
}

// Addr returns the address while the server is listening, else "".
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// begin counts a delivery, unless the server is stopping.
func (s *Server) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return false
	}
	s.deliveries++
	return true
}

func (s *Server) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliveries--
	if s.stopping && s.deliveries == 0 {
		close(s.idle)
	}
}

// session is a connection. Postfix uses it for several messages.
// With the command BDAT LMTPData runs beside the other methods.
type session struct {
	server *Server

	mu         sync.Mutex
	sender     string
	recipients []string // as postfix wrote them
	delivering bool
	closed     bool
}

func (c *session) Mail(from string, _ *smtp.MailOptions) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sender = from
	return nil
}

func (c *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	known, err := c.server.inbox.HasEmail(c.server.ctx, to)
	if err != nil {
		log.Printf("LMTP server: unable to look for a recipient: %v", err)
		return errTemporary
	}
	if !known {
		return errUnknownRecipient
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recipients = append(c.recipients, to)
	return nil
}

// LMTPData has an answer for each recipient.
func (c *session) LMTPData(r io.Reader, status smtp.StatusCollector) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		log.Printf("LMTP server: incomplete message: %v", err)
		return errTemporary
	}
	// Only now: a sender that stalls isn't a delivery that Stop has to wait for.
	sender, recipients, ok := c.begin()
	if !ok {
		return errStopping
	}
	received := time.Now()
	for _, to := range recipients {
		// Every mail has its own attachments, it may be deleted without the others.
		// If it was stored before, postfix didn't get the answer the last time.
		_, err := c.server.inbox.Deliver(c.server.ctx, raw, delivery.Envelope{Sender: sender, Recipient: to, Received: received})
		if err != nil {
			log.Printf("LMTP server: unable to store a mail for %s, postfix has to repeat it: %v", strings.ToLower(to), err)
			status.SetStatus(to, errTemporary)
			continue
		}
		status.SetStatus(to, nil)
	}
	return nil
}

// Data is only used without LMTP.
func (c *session) Data(io.Reader) error { return errTemporary }

// Reset is called after the answers are written, too.
func (c *session) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sender, c.recipients = "", nil
	c.finish()
}

func (c *session) Logout() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.finish()
	return nil
}

// begin returns copies. After Reset or Logout nobody would end the delivery or
// get the answer, so it isn't ok then.
func (c *session) begin() (sender string, recipients []string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.delivering || len(c.recipients) == 0 || !c.server.begin() {
		return "", nil, false
	}
	c.delivering = true
	return c.sender, slices.Clone(c.recipients), true
}

// finish needs the lock.
func (c *session) finish() {
	if c.delivering {
		c.delivering = false
		c.server.end()
	}
}

type logger struct{}

func (logger) Printf(format string, v ...any) { log.Printf("LMTP server: "+format, v...) }
func (logger) Println(v ...any)               { log.Println(append([]any{"LMTP server:"}, v...)...) }
