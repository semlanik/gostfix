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
	"log"
	"time"

	"github.com/fsnotify/fsnotify"
)

func (ms *MailScanner) ServiceName() string {
	if ms.watcher == nil {
		return "Mailbox Importer"
	}
	return "Mail Scanner"
}

func (ms *MailScanner) Run() {
	// Without watcher the channels are nil, nothing is ever received from them.
	var events chan fsnotify.Event
	var watchErrors chan error
	if ms.watcher != nil {
		defer ms.watcher.Close()
		events, watchErrors = ms.watcher.Events, ms.watcher.Errors
	}

	if ms.ctx.Err() != nil {
		return
	}
	ms.reconfigure()
	var retry <-chan time.Time
	for {
		if !ms.updateError() {
			retry = nil
		} else if retry == nil {
			retry = time.After(ms.retryInterval)
		}

		select {
		case <-ms.ctx.Done():
			return
		case <-ms.reconfigureCh:
			ms.reconfigure()
		case <-retry:
			retry = nil
			ms.repeatFailed()
		case event, ok := <-events:
			if !ok {
				log.Printf("Unable to read mail watcher event. Mail scanner restart is needed.")
				return
			}
			if event.Has(fsnotify.Write) {
				ms.fileChanged(event.Name)
			}
		case err, ok := <-watchErrors:
			if !ok {
				log.Printf("Unable to read mail watcher errors. Mail scanner restart is needed.")
				return
			}
			// Events may be lost, so everything is read again.
			log.Println("Mail watcher error:", err)
			ms.reconfigure()
		}
	}
}

func (ms *MailScanner) fileChanged(path string) {
	for mailbox, mailboxPath := range ms.emailMaps {
		if mailboxPath == path {
			ms.readMailbox(mailbox)
			return
		}
	}
	log.Printf("Invalid path update triggered: %s", path)
}

// repeatFailed also watches files that couldn't be created before.
func (ms *MailScanner) repeatFailed() {
	if ms.reconfigureFailed != nil {
		ms.reconfigure()
		return
	}
	for mailbox := range ms.failed {
		if ms.ctx.Err() != nil {
			return
		}
		if ms.watcher != nil {
			if err := ms.watch(ms.emailMaps[mailbox]); err != nil {
				ms.failed[mailbox] = err
				continue
			}
		}
		ms.readMailbox(mailbox)
	}
}

// Stop also ends a running delivery, its mail stays in the file.
func (ms *MailScanner) Stop() {
	ms.cancel()
}

func (ms *MailScanner) Error() string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.lastErr
}
