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
	"errors"
	"fmt"
	"io"
	"os"

	"gostfix/config"
	"gostfix/db"

	"golang.org/x/term"
)

// UserEmailManager is the subset of db.Storage used by gostfixmanage.
type UserEmailManager interface {
	AddUser(user, password, fullName string) error
	RemoveUser(user string) error
	AddEmail(user, email string) error
	RemoveEmail(user, email string) error
}

func usage(out io.Writer) {
	fmt.Fprint(out, `Usage: gostfixmanage [type] [command] ...

Type:
	user - adds or removes user
	email - adds or removes email

Commands:
	add - adds record to gostfix database
	rm - removes record from gostfix database
`)
}

func main() {
	if len(os.Args) < 4 {
		usage(os.Stdout)
		os.Exit(1)
	}

	serviceConfig, err := config.LoadServiceConfig("data/gostfix.json", os.Args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	cfg, ok := serviceConfig.Databases["gostfix"]
	if !ok {
		fmt.Fprintln(os.Stderr, "Error: database configuration 'gostfix' not found")
		os.Exit(1)
	}
	cfg.UseExternalConfig = true

	storage, err := db.NewStorage(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error connecting to database: %v\n", err)
		os.Exit(1)
	}

	readPassword := func() (string, error) {
		fmt.Print("Password:")
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Print("\n")
		if err != nil {
			return "", err
		}
		return string(password), nil
	}

	if err := run(os.Args[1:], storage, readPassword, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, storage UserEmailManager, readPassword func() (string, error), out io.Writer) error {
	if len(args) < 3 {
		usage(out)
		return errors.New("insufficient arguments")
	}

	switch args[0] {
	case "user":
		return manageUsers(args[1:], storage, readPassword, out)
	case "email":
		return manageEmails(args[1:], storage, out)
	default:
		usage(out)
		return fmt.Errorf("unknown type %q", args[0])
	}
}

func manageUsers(args []string, storage UserEmailManager, readPassword func() (string, error), out io.Writer) error {
	if len(args) < 2 {
		usage(out)
		return errors.New("insufficient user arguments")
	}

	switch args[0] {
	case "add":
		password, err := readPassword()
		if err != nil {
			return fmt.Errorf("error reading password: %w", err)
		}
		if err := storage.AddUser(args[1], password, ""); err != nil {
			return fmt.Errorf("error adding user: %w", err)
		}
		return nil
	case "rm":
		if err := storage.RemoveUser(args[1]); err != nil {
			return fmt.Errorf("error removing user: %w", err)
		}
		return nil
	default:
		usage(out)
		return fmt.Errorf("unknown user command %q", args[0])
	}
}

func manageEmails(args []string, storage UserEmailManager, out io.Writer) error {
	if len(args) < 3 {
		usage(out)
		return errors.New("insufficient email arguments")
	}

	switch args[0] {
	case "add":
		if err := storage.AddEmail(args[1], args[2]); err != nil {
			return fmt.Errorf("error adding email: %w", err)
		}
		return nil
	case "rm":
		if err := storage.RemoveEmail(args[1], args[2]); err != nil {
			return fmt.Errorf("error removing email: %w", err)
		}
		return nil
	default:
		usage(out)
		return fmt.Errorf("unknown email command %q", args[0])
	}
}
