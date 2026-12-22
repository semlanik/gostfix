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
	"fmt"
	"log"
	"net/http"
	"sync"

	"gostfix/common"

	"github.com/gorilla/websocket"
)

type webNotification struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type websocketChannel struct {
	connection *websocket.Conn
	channel    chan any
	done       chan struct{}
	closeOnce  sync.Once
}

func (c *websocketChannel) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.connection.Close()
	})
}

type webNotifier struct {
	server        *Server
	notifiers     map[string]*websocketChannel
	notifiersLock sync.Mutex
}

func NewWebNotifier() *webNotifier {
	return &webNotifier{
		notifiers: make(map[string]*websocketChannel),
	}
}

func (wn *webNotifier) NotifyMaiboxUpdate(email string, stats []*common.FolderStat) {
	if channel, ok := wn.getNotifier(email); ok {
		select {
		case channel.channel <- stats:
		case <-channel.done:
		default:
		}
	}
}

func (wn *webNotifier) NotifyNewMail(email string, m common.MailMetadata) {
	if channel, ok := wn.getNotifier(email); ok {
		select {
		case channel.channel <- &m:
		case <-channel.done:
		default:
		}
	}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

func (wn *webNotifier) handleNotifierRequest(w http.ResponseWriter, r *http.Request, email string) {
	fmt.Printf("New web socket session start %s\n", email)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Could not upgrade websocket %s\n", err)
		return
	}

	c := &websocketChannel{
		connection: conn,
		channel:    make(chan any, 10),
		done:       make(chan struct{}),
	}
	wn.addNotifier(email, c)

	conn.SetCloseHandler(func(code int, text string) error {
		fmt.Printf("Web socket session end %s\n", email)
		wn.removeNotifier(email)
		c.close()
		return nil
	})

	// Read loop so control/close frames from client are processed.
	go func() {
		defer func() {
			wn.removeNotifier(email)
			c.close()
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	go wn.handleNotifications(email, c)
}

func (wn *webNotifier) handleNotifications(email string, c *websocketChannel) {
	defer func() {
		wn.removeNotifier(email)
		c.close()
	}()

	for {
		select {
		case <-c.done:
			return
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
			if err = c.connection.WriteMessage(websocket.TextMessage, out); err != nil {
				log.Println(err.Error())
				return
			}
		}
	}
}

func (wn *webNotifier) getNotifier(email string) (channel *websocketChannel, ok bool) {
	wn.notifiersLock.Lock()
	defer wn.notifiersLock.Unlock()
	channel, ok = wn.notifiers[email]
	return
}

func (wn *webNotifier) addNotifier(email string, channel *websocketChannel) {
	wn.notifiersLock.Lock()
	defer wn.notifiersLock.Unlock()
	wn.notifiers[email] = channel
}

func (wn *webNotifier) removeNotifier(email string) {
	wn.notifiersLock.Lock()
	defer wn.notifiersLock.Unlock()
	delete(wn.notifiers, email)
}
