/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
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

package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"gostfix/config"
	"gostfix/vmailbox"
)

// Exit codes for postfix, see sysexits.h.
const (
	tryAgain = 75 // EX_TEMPFAIL: the mail stays in the queue
	noUser   = 67 // EX_NOUSER: the mail goes back to the sender
)

// errInvalidName is the only error that trying again can't change.
var errInvalidName = errors.New("invalid mailbox name")

// writeMail is replaced by tests of a full disk.
var writeMail = func(f *os.File, data []byte) (int, error) { return f.Write(data) }

func deliver(baseDir, mailbox string, r io.Reader) error {
	if mailbox == "" || mailbox == "." || mailbox == ".." || strings.ContainsAny(mailbox, "/\\\x00") {
		return fmt.Errorf("%w %q", errInvalidName, mailbox)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("failed reading input: %w", err)
	}

	target := filepath.Join(baseDir, mailbox)
	output, err := openLocked(target)
	if err != nil {
		return err
	}
	// After the mail is on the disk an error of Close changes nothing: postfix
	// would only deliver it twice.
	defer output.Close()
	if err := appendMail(output, escapeSeparators(data)); err != nil {
		return fmt.Errorf("failed writing mailbox %s: %w", target, err)
	}
	return nil
}

// openLocked returns the mailbox file with the lock that the mail scanner uses to
// read and truncate it. The lock ends when the file is closed.
func openLocked(target string) (*os.File, error) {
	for range 100 {
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return nil, fmt.Errorf("can't open mailbox %s: %w", target, err)
		}
		lock := &syscall.Flock_t{Type: syscall.F_WRLCK}
		if err := syscall.FcntlFlock(output.Fd(), syscall.F_SETLKW, lock); err != nil {
			_ = output.Close()
			return nil, fmt.Errorf("can't lock mailbox %s: %w", target, err)
		}
		// While this waited the file may have been removed or replaced. Nobody
		// would read what is written to the old one.
		opened, err := output.Stat()
		if err == nil {
			var present os.FileInfo
			if present, err = os.Stat(target); err == nil && os.SameFile(opened, present) {
				return output, nil
			}
		}
		_ = output.Close()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("can't check mailbox %s: %w", target, err)
		}
	}
	return nil, fmt.Errorf("mailbox %s is replaced all the time", target)
}

// appendMail leaves the file as it was if there is an error: postfix repeats the
// mail, and half of one would spoil the next.
func appendMail(f *os.File, data []byte) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	n, err := writeMail(f, data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		return errors.Join(err, f.Truncate(info.Size()))
	}
	return nil
}

// mailboxOf returns the mailbox for an address, which may have an extension. The
// map of postfix knows whether the address itself has a mailbox.
func mailboxOf(postfix config.Postfix, address string) (string, error) {
	short := config.StripExtension(address, config.RecipientDelimiter(postfix))
	if short == address {
		return address, nil
	}
	path, err := config.MailboxMap(postfix)
	if err != nil {
		return "", err
	}
	for _, mailbox := range []string{strings.ToLower(address), strings.ToLower(short)} {
		found, err := vmailbox.Contains(path, mailbox)
		if err != nil {
			return "", fmt.Errorf("can't look for %s in %s: %w", mailbox, path, err)
		}
		if found {
			return mailbox, nil
		}
	}
	return "", fmt.Errorf("neither %s nor %s is in %s", address, short, path)
}

var separatorLike = regexp.MustCompile(`(?m)^>*From(?:\s|$)`)

// escapeSeparators adds ">" to the lines that look like the start of a message,
// except the first one, which is written by postfix. The scanner removes it.
func escapeSeparators(message []byte) []byte {
	start := 0
	if bytes.HasPrefix(message, []byte("From ")) {
		start = bytes.IndexByte(message, '\n') + 1
	}
	return append(message[:start:start], separatorLike.ReplaceAll(message[start:], []byte(">$0"))...)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin))
}

func run(args []string, mail io.Reader) int {
	err := deliverTo(args, mail)
	if err == nil {
		return 0
	}
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, errInvalidName) {
		return noUser
	}
	// Also for mistakes in the configuration, the administrator can correct them.
	return tryAgain
}

func deliverTo(args []string, mail io.Reader) error {
	if len(args) != 1 {
		return errors.New("usage: transport <mailbox>")
	}

	// Postfix sets the variable for the programs that it runs.
	configDir := cmp.Or(os.Getenv("MAIL_CONFIG"), "/etc/postfix")
	mainCF := filepath.Join(configDir, "main.cf")
	postfix, err := config.LoadPostfix(mainCF)
	if err != nil {
		return err
	}
	baseDir, err := config.MailboxBase(mainCF)
	if err != nil {
		return err
	}
	mailbox, err := mailboxOf(postfix, args[0])
	if err != nil {
		return err
	}
	return deliver(baseDir, mailbox, mail)
}
