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
	"sync"
	"time"

	"gostfix/common"
)

// subscriber is an open page.
type subscriber struct {
	user, token string // of the session that opened it
	events      chan any
	done        chan struct{} // closed when it has to end
	closeOnce   sync.Once
}

func newSubscriber(user, token string) *subscriber {
	return &subscriber{user: user, token: token, events: make(chan any, 10), done: make(chan struct{})}
}

func (c *subscriber) close() {
	c.closeOnce.Do(func() { close(c.done) })
}

const (
	pageWriteTimeout = 10 * time.Second
	pagePing         = 30 * time.Second // nginx cuts silent connections after a minute
)

// webNotifier sends new mails and counters to the open pages of a mailbox.
type webNotifier struct {
	ping time.Duration
	// writeTimeout is how long a page may take to read.
	writeTimeout time.Duration

	mu        sync.Mutex
	notifiers map[string]map[*subscriber]struct{} // by address, one for each page
	closed    bool
}

func NewWebNotifier() *webNotifier {
	return &webNotifier{
		ping:         pagePing,
		writeTimeout: pageWriteTimeout,
		notifiers:    make(map[string]map[*subscriber]struct{}),
	}
}

func (wn *webNotifier) NotifyMaiboxUpdate(email string, stats []*common.FolderStat) {
	wn.notify(email, stats)
}

func (wn *webNotifier) NotifyNewMail(email string, m common.MailMetadata) {
	wn.notify(email, &m)
}

// notify never waits: a page that doesn't read loses notifications.
func (wn *webNotifier) notify(email string, data any) {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	for c := range wn.notifiers[email] {
		select {
		case c.events <- data:
		default:
		}
	}
}

func (wn *webNotifier) isClosed() bool {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	return wn.closed
}

func (wn *webNotifier) add(email string, c *subscriber) bool {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	if wn.closed {
		return false
	}
	if wn.notifiers[email] == nil {
		wn.notifiers[email] = make(map[*subscriber]struct{})
	}
	wn.notifiers[email][c] = struct{}{}
	return true
}

// remove also closes the channel. Other pages of the address stay connected.
func (wn *webNotifier) remove(email string, c *subscriber) {
	wn.mu.Lock()
	delete(wn.notifiers[email], c)
	if len(wn.notifiers[email]) == 0 {
		delete(wn.notifiers, email)
	}
	wn.mu.Unlock()
	c.close()
}

// closeIf closes the channels that match. Their goroutines remove them.
func (wn *webNotifier) closeIf(match func(c *subscriber) bool) {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	for _, channels := range wn.notifiers {
		for c := range channels {
			if match(c) {
				delete(channels, c)
				c.close()
			}
		}
	}
}

// closeSession is for a session that ended.
func (wn *webNotifier) closeSession(user, token string) {
	wn.closeIf(func(c *subscriber) bool { return c.user == user && c.token == token })
}

// closeOthers keeps only the pages of one session of the user.
func (wn *webNotifier) closeOthers(user, token string) {
	wn.closeIf(func(c *subscriber) bool { return c.user == user && c.token != token })
}

// closeAll is for the end of the server, which would wait for these streams.
func (wn *webNotifier) closeAll() {
	wn.mu.Lock()
	wn.closed = true
	wn.mu.Unlock()
	wn.closeIf(func(*subscriber) bool { return true })
}
