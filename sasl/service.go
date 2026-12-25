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

package sasl

import (
	"errors"
	"log"
	"net"
	"time"

	"gostfix/config"
)

func (s *SaslServer) ServiceName() string {
	return "SASL Server"
}

func (s *SaslServer) Run() {
	addr := s.addr
	if addr == "" {
		addr = "127.0.0.1:" + config.ConfigInstance().SASLPort
	}

	l, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.mu.Unlock()
		log.Printf("Could not start SASL server: %s\n", err)
		return
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		_ = l.Close()
		return
	}
	s.listener = l
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.listener = nil
		s.mu.Unlock()
		_ = l.Close()
	}()

	log.Printf("Listen sasl on: %s\n", l.Addr().String())
	defer s.waitForHandlers()

	for {
		conn, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			stopped := s.stopped
			if !stopped && errors.Is(err, net.ErrClosed) {
				s.lastErr = err.Error()
			}
			s.mu.Unlock()
			if stopped || errors.Is(err, net.ErrClosed) {
				return
			}
			// For example too many open files, that may get better.
			log.Println("Error accepting:", err.Error())
			time.Sleep(acceptPause)
			continue
		}
		if !s.register(conn) {
			_ = conn.Close()
			return
		}
		cuid := s.cuid.Add(1)
		go func() {
			defer s.unregister(conn)
			s.handleRequest(conn, cuid)
		}()
	}
}

const (
	acceptPause = 100 * time.Millisecond
	stopTimeout = 5 * time.Second // the database may not answer
)

func (s *SaslServer) register(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.connections[conn] = struct{}{}
	s.handlers.Add(1)
	return true
}

func (s *SaslServer) unregister(conn net.Conn) {
	s.mu.Lock()
	delete(s.connections, conn)
	s.mu.Unlock()
	s.handlers.Done()
}

func (s *SaslServer) waitForHandlers() {
	done := make(chan struct{})
	go func() {
		s.handlers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stopTimeout):
		log.Print("SASL requests are still running")
	}
}

// Addr returns the bound listener address while running, or empty string if not listening.
func (s *SaslServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

func (s *SaslServer) Stop() {
	s.mu.Lock()
	s.stopped = true
	l := s.listener
	for conn := range s.connections {
		_ = conn.Close()
	}
	s.mu.Unlock()
	if l != nil {
		_ = l.Close()
	}
}

func (s *SaslServer) Error() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}
