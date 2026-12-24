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

package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"gostfix/delivery"
	"gostfix/utils"

	"github.com/fsnotify/fsnotify"
)

const defaultRetryInterval = 30 * time.Second

// MailStorage is the subset of db.Storage required by MailScanner, besides the inbox.
type MailStorage interface {
	GetAllEmails() ([]string, error)
	ReadEmailMaps() (map[string]string, error)
}

// MailScanner is the delivery.Receiver of the mails in mailbox files.
type MailScanner struct {
	watcher       *fsnotify.Watcher // nil if the files are only imported
	emailMaps     map[string]string
	storage       MailStorage
	inbox         *delivery.Inbox
	reconfigureCh chan struct{}
	retryInterval time.Duration // between attempts to read what couldn't be stored

	ctx    context.Context
	cancel context.CancelFunc

	// What has to be repeated. Only used by Run.
	failed            map[string]error // by mailbox
	reconfigureFailed error

	mu      sync.Mutex
	lastErr string
}

// NewMailScanner creates a scanner that watches the files that postfix writes.
func NewMailScanner(storage MailStorage, inbox *delivery.Inbox) (*MailScanner, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	ms := NewMailImporter(storage, inbox)
	ms.watcher = watcher
	return ms, nil
}

// NewMailImporter creates a scanner for the time when postfix doesn't write
// mailbox files anymore: it stores what is left in them and removes them.
func NewMailImporter(storage MailStorage, inbox *delivery.Inbox) *MailScanner {
	ms := &MailScanner{
		storage:       storage,
		inbox:         inbox,
		reconfigureCh: make(chan struct{}, 1),
		retryInterval: defaultRetryInterval,
		failed:        map[string]error{},
	}
	ms.ctx, ms.cancel = context.WithCancel(context.Background())
	return ms
}

func (ms *MailScanner) Reconfigure() {
	select {
	case ms.reconfigureCh <- struct{}{}:
	default: // it will run anyway
	}
}

func (ms *MailScanner) checkEmailRegistered(email string) bool {
	emails, err := ms.storage.GetAllEmails()
	if err != nil {
		return false
	}
	return slices.Contains(emails, email)
}

// reconfigure reads the mailbox files of all addresses. ReadEmailMaps also
// updates the map of postfix.
func (ms *MailScanner) reconfigure() {
	log.Printf("Reconfiguring mail scanner")
	emailMaps, err := ms.storage.ReadEmailMaps()
	ms.reconfigureFailed = err
	if err != nil {
		log.Printf("Mail scanner reconfigure failed: %v", err)
		return
	}
	ms.emailMaps = emailMaps
	clear(ms.failed)
	for mailbox, path := range emailMaps {
		if ms.ctx.Err() != nil {
			return
		}
		if ms.watcher != nil {
			if err := ms.watch(path); err != nil {
				log.Printf("Unable to watch the mailbox file of %s: %v", mailbox, err)
				ms.failed[mailbox] = err
				continue
			}
		}
		ms.readMailbox(mailbox)
	}
}

// watch has to be called before the file is read, or a mail between both would
// wait for the next one.
func (ms *MailScanner) watch(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0644)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return ms.watcher.Add(path)
}

// readMailbox stores the mails of a file and remembers whether that worked.
func (ms *MailScanner) readMailbox(mailbox string) {
	count, err := ms.readMailFile(mailbox, ms.emailMaps[mailbox])
	if err != nil {
		log.Printf("Unable to store the mails of %s, they stay in the mailbox file: %v", mailbox, err)
		ms.failed[mailbox] = err
		return
	}
	delete(ms.failed, mailbox)
	if count > 0 {
		log.Printf("%d new mails for %s", count, mailbox)
	}
}

// readMailFile empties or removes the file only after all its mails are stored.
// The file is locked all the time, so postfix waits.
func (ms *MailScanner) readMailFile(mailbox, path string) (count int, err error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	file, err := utils.OpenAndLockWait(path)
	if err != nil {
		return 0, err
	}
	defer file.CloseAndUnlock()

	messages, err := readMbox(file, mailbox)
	if err != nil {
		return 0, fmt.Errorf("unable to read the mailbox file: %w", err)
	}
	for _, m := range messages {
		stored, err := ms.inbox.Deliver(ms.ctx, m.raw, m.envelope)
		if err != nil {
			return count, err
		}
		if stored {
			count++
		}
	}
	if ms.watcher == nil {
		return count, os.Remove(path)
	}
	if len(messages) == 0 {
		return 0, nil // truncating is a change, that would never end
	}
	return count, file.Truncate(0)
}

// updateError reports what has to be repeated, "" if there is nothing.
func (ms *MailScanner) updateError() (repeat bool) {
	err := ms.reconfigureFailed
	for _, failed := range ms.failed {
		if err == nil {
			err = failed
		}
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.lastErr = ""
	if err != nil {
		ms.lastErr = err.Error()
	}
	return err != nil
}
