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
	"sync"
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
	cfg := s.activeConfig()
	if cfg.WebTLSCert == "" {
		return s.httpServer.ListenAndServe()
	}

	loader := &certLoader{certFile: cfg.WebTLSCert, keyFile: cfg.WebTLSKey}
	if _, err := loader.getCertificate(nil); err != nil {
		return err
	}
	s.httpServer.TLSConfig = &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: loader.getCertificate,
	}
	return s.httpServer.ListenAndServeTLS("", "")
}

// certLoader serves a certificate from disk and picks up renewed files.
type certLoader struct {
	certFile, keyFile string

	mu      sync.Mutex
	cert    *tls.Certificate
	modTime time.Time
}

func (l *certLoader) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	info, err := os.Stat(l.certFile)
	if err == nil && l.cert != nil && info.ModTime().Equal(l.modTime) {
		return l.cert, nil
	}
	if err == nil {
		var cert tls.Certificate
		if cert, err = tls.LoadX509KeyPair(l.certFile, l.keyFile); err == nil {
			l.cert, l.modTime = &cert, info.ModTime()
			return l.cert, nil
		}
	}
	if l.cert != nil {
		// A renewal may be half written, keep the working certificate.
		log.Printf("Unable to reload TLS certificate: %v", err)
		return l.cert, nil
	}
	return nil, err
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
