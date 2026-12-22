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
	"fmt"
	"log"
	"os"
	"slices"
	"sync"

	"gostfix/common"
	"gostfix/utils"

	"github.com/fsnotify/fsnotify"
)

const (
	SignalReconfigure = iota
	SignalStop
)

// MailStorage is the subset of db.Storage required by MailScanner.
type MailStorage interface {
	GetAllEmails() ([]string, error)
	ReadEmailMaps() (map[string]string, error)
	SaveMail(email, folder string, m *common.Mail, read bool) error
}

type MailScanner struct {
	watcher         *fsnotify.Watcher
	emailMaps       map[string]string
	storage         MailStorage
	attachmentsPath string
	signalChannel   chan int

	mu      sync.Mutex
	lastErr string
}

func NewMailScanner(storage MailStorage, attachmentsPath string) (*MailScanner, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	if attachmentsPath != "" && !utils.DirectoryExists(attachmentsPath) {
		if err := os.MkdirAll(attachmentsPath, 0755); err != nil {
			_ = watcher.Close()
			return nil, err
		}
	}

	return &MailScanner{
		watcher:         watcher,
		storage:         storage,
		attachmentsPath: attachmentsPath,
		signalChannel:   make(chan int, 4),
	}, nil
}

func (ms *MailScanner) Reconfigure() {
	select {
	case ms.signalChannel <- SignalReconfigure:
	default:
	}
}

func (ms *MailScanner) checkEmailRegistered(email string) bool {
	emails, err := ms.storage.GetAllEmails()
	if err != nil {
		return false
	}
	return slices.Contains(emails, email)
}

func (ms *MailScanner) reconfigure() error {
	log.Printf("Reconfiguring mail scanner")
	emailMaps, err := ms.storage.ReadEmailMaps()
	if err != nil {
		ms.setError(err)
		return err
	}
	ms.emailMaps = emailMaps

	for mailbox, mailPath := range ms.emailMaps {
		if !utils.FileExists(mailPath) {
			file, err := os.Create(mailPath)
			if err != nil {
				fmt.Printf("Unable to create mailbox for watching %s\n", err)
				continue
			}
			_ = file.Close()
		}

		mails := ms.readMailFile(mailPath)
		for _, mail := range mails {
			if err := ms.storage.SaveMail(mailbox, common.Inbox, mail, false); err != nil {
				log.Printf("Unable to save mail for %s: %v", mailbox, err)
			}
		}
		log.Printf("New email for %s, emails read %d", mailPath, len(mails))

		if err := ms.watcher.Add(mailPath); err != nil {
			fmt.Printf("Unable to add mailbox for watching: %v\n", err)
		} else {
			fmt.Printf("Add mail file %s for watching\n", mailPath)
		}
	}
	return nil
}

func (ms *MailScanner) readMailFile(mailPath string) []*common.Mail {
	log.Println("Read mail file")
	defer log.Println("Exit read mail file")
	if !utils.FileExists(mailPath) {
		return nil
	}

	file, err := utils.OpenAndLockWait(mailPath)
	if err != nil {
		return nil
	}
	defer file.CloseAndUnlock()

	mails := parseReader(file, ms.attachmentsPath)
	if len(mails) > 0 {
		_ = file.Truncate(0)
	}

	return mails
}

func (ms *MailScanner) setError(err error) {
	if err == nil {
		return
	}
	ms.mu.Lock()
	ms.lastErr = err.Error()
	ms.mu.Unlock()
}
