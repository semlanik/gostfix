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

package web

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

func (s *Server) ServiceName() string {
	return "Web Server"
}

func (s *Server) Run() {
	if err := s.listenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.mu.Unlock()
	}
}

func (s *Server) listenAndServe() error {
	if s.certificate == nil {
		return s.httpServer.ListenAndServe()
	}
	if err := s.certificate.load(); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go s.certificate.watch(done)
	return s.httpServer.ListenAndServeTLS("", "")
}

// certificateInterval is how often the files are compared.
const certificateInterval = 10 * time.Second

// certLoader serves a certificate from disk and picks up renewed files. Only one
// goroutine may load, all connections read.
type certLoader struct {
	certFile, keyFile string

	cert     atomic.Pointer[tls.Certificate]
	modTimes [2]time.Time // of the loaded files
	lastErr  string
}

func (l *certLoader) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if cert := l.cert.Load(); cert != nil {
		return cert, nil
	}
	return nil, errors.New("no certificate is loaded")
}

// load reads the files if they changed.
func (l *certLoader) load() error {
	var modTimes [2]time.Time
	for i, name := range []string{l.certFile, l.keyFile} {
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		modTimes[i] = info.ModTime()
	}
	if l.cert.Load() != nil && modTimes[0].Equal(l.modTimes[0]) && modTimes[1].Equal(l.modTimes[1]) {
		return nil
	}
	cert, err := tls.LoadX509KeyPair(l.certFile, l.keyFile)
	if err != nil {
		return err
	}
	l.modTimes = modTimes
	l.cert.Store(&cert)
	return nil
}

// reload keeps the working certificate if there is a problem: a renewal may be
// half written. The same problem is logged once.
func (l *certLoader) reload() {
	text := ""
	if err := l.load(); err != nil {
		text = err.Error()
	}
	if text != "" && text != l.lastErr {
		log.Printf("Unable to reload TLS certificate: %s", text)
	}
	l.lastErr = text
}

func (l *certLoader) watch(done <-chan struct{}) {
	ticker := time.NewTicker(certificateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			l.reload()
		}
	}
}

func (s *Server) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.httpServer.Shutdown(ctx)
}

func (s *Server) Error() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}
