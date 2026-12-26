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
	"context"
	"sync"
	"time"
)

// An encrypted attachment is decrypted in memory, so only a few may be there at once.
const (
	downloadsAtOnce  = 8
	downloadsPerUser = 2
	downloadWait     = 10 * time.Second
	downloadTimeout  = 5 * time.Minute // for sending: a slow reader keeps the memory
)

type downloadLimit struct {
	all  chan struct{}
	wait time.Duration // for a slot

	mu    sync.Mutex
	users map[string]*userDownloads
}

type userDownloads struct {
	slots chan struct{}
	refs  int // requests that have a slot or wait for one
}

func newDownloadLimit() *downloadLimit {
	return &downloadLimit{all: make(chan struct{}, downloadsAtOnce), wait: downloadWait, users: make(map[string]*userDownloads)}
}

// acquire waits until ctx ends for a slot. release has to be called if ok.
func (l *downloadLimit) acquire(ctx context.Context, user string) (release func(), ok bool) {
	l.mu.Lock()
	own := l.users[user]
	if own == nil {
		own = &userDownloads{slots: make(chan struct{}, downloadsPerUser)}
		l.users[user] = own
	}
	own.refs++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if own.refs--; own.refs == 0 {
			delete(l.users, user)
		}
	}

	// The one of the user first: who waits for it doesn't take one of the others.
	select {
	case own.slots <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, false
	}
	select {
	case l.all <- struct{}{}:
	case <-ctx.Done():
		<-own.slots
		leave()
		return nil, false
	}
	return func() {
		<-l.all
		<-own.slots
		leave()
	}, true
}
