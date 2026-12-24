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

// Package delivery is the way of a mail from postfix to the database. Postfix
// has several ways to pass it on, each one is a Receiver. All of them store it
// with an Inbox.
package delivery

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"gostfix/common"
	"gostfix/service"
	"gostfix/utils"
)

// deliveryTimeout is the time that a single request to the database has.
const deliveryTimeout = time.Minute

// Receiver takes mail from postfix and delivers it to an Inbox. Postfix must be
// able to repeat a delivery that failed, or the receiver has to repeat it.
type Receiver interface {
	service.NanoService
	// Reconfigure is called after addresses were added.
	common.Scanner
}

// Receivers are used together, for example during the change to another one.
type Receivers []Receiver

func (r Receivers) Reconfigure() {
	for _, receiver := range r {
		receiver.Reconfigure()
	}
}

// Storage is the subset of db.Storage required by Inbox.
type Storage interface {
	HasEmail(ctx context.Context, email string) (bool, error)
	// DeliverMail returns common.ErrMailExists if there is a mail with this id.
	DeliverMail(ctx context.Context, email, id string, m *common.Mail) error
}

// Inbox stores the mail of all receivers.
type Inbox struct {
	storage         Storage
	attachmentsPath string

	mu      sync.Mutex
	running map[string]chan struct{} // by ID, closed at the end of the delivery
}

// NewInbox creates the directory of the attachments. Without one they are dropped.
func NewInbox(storage Storage, attachmentsPath string) (*Inbox, error) {
	if attachmentsPath != "" && !utils.DirectoryExists(attachmentsPath) {
		if err := os.MkdirAll(attachmentsPath, 0755); err != nil {
			return nil, err
		}
	}
	return &Inbox{storage: storage, attachmentsPath: attachmentsPath, running: map[string]chan struct{}{}}, nil
}

// HasEmail tells whether there is an inbox for the address, in any case.
func (i *Inbox) HasEmail(ctx context.Context, email string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	return i.storage.HasEmail(ctx, strings.ToLower(email))
}

// acquire waits until no other attempt delivers the same mail. They use the same
// attachment files, and each one removes them if it fails.
func (i *Inbox) acquire(ctx context.Context, id string) (release func(), err error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		i.mu.Lock()
		other, busy := i.running[id]
		if !busy {
			done := make(chan struct{})
			i.running[id] = done
			i.mu.Unlock()
			return func() {
				i.mu.Lock()
				defer i.mu.Unlock()
				delete(i.running, id)
				close(done)
			}, nil
		}
		i.mu.Unlock()
		select {
		case <-other:
		case <-ctx.Done():
		}
	}
}

// Deliver returns without an error once the mail can't be lost anymore. stored
// is false if an earlier attempt has stored it already. After an error nothing
// stays, and the same call may be repeated.
func (i *Inbox) Deliver(ctx context.Context, raw []byte, env Envelope) (stored bool, err error) {
	env.Recipient = strings.ToLower(env.Recipient)
	if env.ID == "" {
		env.ID = MessageID(env.Recipient, raw)
	}
	release, err := i.acquire(ctx, env.ID)
	if err != nil {
		return false, err
	}
	defer release()

	message, err := parseMessage(raw, env, i.attachmentsPath)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	err = i.storage.DeliverMail(ctx, env.Recipient, message.ID, message.Mail)
	if errors.Is(err, common.ErrMailExists) {
		return false, nil
	}
	if err != nil {
		message.discard(i.attachmentsPath)
		return false, err
	}
	return true, nil
}
