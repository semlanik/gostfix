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
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"gostfix/config"
)

func deliver(baseDir, mailbox string, r io.Reader) error {
	if mailbox == "" || strings.Contains(mailbox, "/") || strings.Contains(mailbox, "\\") || mailbox == "." || mailbox == ".." {
		return fmt.Errorf("invalid mailbox name %q", mailbox)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("failed reading input: %w", err)
	}

	data = escapeSeparators(data)

	target := filepath.Join(baseDir, mailbox)
	output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("can't open mailbox %s: %w", target, err)
	}

	// The mail scanner reads and truncates the file under the same kind of lock.
	// It is released when the file is closed.
	lock := &syscall.Flock_t{Type: syscall.F_WRLCK}
	if err := syscall.FcntlFlock(output.Fd(), syscall.F_SETLKW, lock); err != nil {
		_ = output.Close()
		return fmt.Errorf("can't lock mailbox %s: %w", target, err)
	}

	bytesWritten, writeErr := output.Write(data)
	closeErr := output.Close()
	if writeErr != nil {
		return fmt.Errorf("failed writing mailbox %s: %w", target, writeErr)
	}
	if bytesWritten != len(data) {
		return errors.New("invalid number of bytes written")
	}
	if closeErr != nil {
		return fmt.Errorf("failed closing mailbox %s: %w", target, closeErr)
	}
	return nil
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

// tryAgain is EX_TEMPFAIL: postfix keeps the mail, any other code returns it to the sender.
const tryAgain = 75

func main() {
	os.Exit(run(os.Args[1:], os.Stdin))
}

func run(args []string, mail io.Reader) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "Usage: transport <mailbox>")
		return 1
	}

	// Postfix sets the variable for the programs that it runs.
	configDir := os.Getenv("MAIL_CONFIG")
	if configDir == "" {
		configDir = "/etc/postfix"
	}
	baseDir, err := config.MailboxBase(filepath.Join(configDir, "main.cf"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return tryAgain
	}

	if err := deliver(baseDir, args[0], mail); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
