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
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"gostfix/common"

	"github.com/gorilla/websocket"
)

type webNotification struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type websocketChannel struct {
	user, token string // of the session that opened it
	connection  *websocket.Conn
	channel     chan any
	done        chan struct{}
	closeOnce   sync.Once
}

func (c *websocketChannel) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.connection.Close()
	})
}

const (
	socketReadLimit    = 4096 // browsers send nothing but answers to pings
	socketWriteTimeout = 10 * time.Second
	socketPing         = 30 * time.Second
)

// webNotifier sends new mails and counters to the open pages of a mailbox.
type webNotifier struct {
	server *Server
	ping   time.Duration

	mu        sync.Mutex
	notifiers map[string]map[*websocketChannel]struct{} // by address, one for each page
	closed    bool
}

func NewWebNotifier() *webNotifier {
	return &webNotifier{
		ping:      socketPing,
		notifiers: make(map[string]map[*websocketChannel]struct{}),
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
		case c.channel <- data:
		default:
		}
	}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

func (wn *webNotifier) handleNotifierRequest(w http.ResponseWriter, r *http.Request, user, token, email string) {
	if wn.isClosed() {
		wn.server.error(http.StatusServiceUnavailable, "The server is stopping", w)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Could not upgrade websocket %s\n", err)
		return
	}

	c := &websocketChannel{
		user:       user,
		token:      token,
		connection: conn,
		channel:    make(chan any, 10),
		done:       make(chan struct{}),
	}
	if !wn.add(email, c) {
		c.close()
		return
	}

	conn.SetReadLimit(socketReadLimit)
	alive := func(string) error { return conn.SetReadDeadline(time.Now().Add(3 * wn.ping)) }
	_ = alive("")
	conn.SetPongHandler(alive)
	// Read loop so control/close frames from client are processed.
	go func() {
		defer wn.remove(email, c)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	go wn.handleNotifications(email, c)
}

func (wn *webNotifier) handleNotifications(email string, c *websocketChannel) {
	defer wn.remove(email, c)
	ticker := time.NewTicker(wn.ping)
	defer ticker.Stop()

	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			// The session may have expired, or gostfixmanage ended it. A database
			// that doesn't answer says nothing about it.
			if ok, err := wn.server.authenticator.Check(c.user, c.token); err == nil && !ok {
				return
			}
			if err := c.connection.WriteControl(websocket.PingMessage, nil, time.Now().Add(socketWriteTimeout)); err != nil {
				return
			}
		case data := <-c.channel:
			var err error
			var out []byte
			switch payload := data.(type) {
			case *common.MailMetadata:
				out, err = json.Marshal(&webNotification{
					Type: "mail",
					Data: &struct {
						Folder string `json:"folder"`
						HTML   string `json:"html"`
					}{
						Folder: payload.Folder,
						HTML:   wn.server.templater.ExecuteMailList([]*common.MailMetadata{payload}),
					},
				})
			case []*common.FolderStat:
				out, err = json.Marshal(&webNotification{
					Type: "stats",
					Data: payload,
				})
			default:
				continue
			}

			if err != nil {
				log.Printf("Unable to marshal notification data %v\n", err)
				continue
			}
			_ = c.connection.SetWriteDeadline(time.Now().Add(socketWriteTimeout))
			if err = c.connection.WriteMessage(websocket.TextMessage, out); err != nil {
				log.Println(err.Error())
				return
			}
		}
	}
}

func (wn *webNotifier) isClosed() bool {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	return wn.closed
}

func (wn *webNotifier) add(email string, c *websocketChannel) bool {
	wn.mu.Lock()
	defer wn.mu.Unlock()
	if wn.closed {
		return false
	}
	if wn.notifiers[email] == nil {
		wn.notifiers[email] = make(map[*websocketChannel]struct{})
	}
	wn.notifiers[email][c] = struct{}{}
	return true
}

// remove also closes the channel. Other pages of the address stay connected.
func (wn *webNotifier) remove(email string, c *websocketChannel) {
	wn.mu.Lock()
	delete(wn.notifiers[email], c)
	if len(wn.notifiers[email]) == 0 {
		delete(wn.notifiers, email)
	}
	wn.mu.Unlock()
	c.close()
}

// closeIf closes the channels that match. Their goroutines remove them.
func (wn *webNotifier) closeIf(match func(c *websocketChannel) bool) {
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
	wn.closeIf(func(c *websocketChannel) bool { return c.user == user && c.token == token })
}

// closeOthers keeps only the pages of one session of the user.
func (wn *webNotifier) closeOthers(user, token string) {
	wn.closeIf(func(c *websocketChannel) bool { return c.user == user && c.token != token })
}

// closeAll is for the end of the server, which doesn't know these connections.
func (wn *webNotifier) closeAll() {
	wn.mu.Lock()
	wn.closed = true
	wn.mu.Unlock()
	wn.closeIf(func(*websocketChannel) bool { return true })
}
