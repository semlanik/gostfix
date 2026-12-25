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
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"

	"gostfix/db"
	"gostfix/internal/build"
)

// formatStore is the data whose format is checked and migrated.
type formatStore interface {
	// Check uses the format of this gostfix if want is 0.
	Check(ctx context.Context, want int, init bool) error
	Migrate(ctx context.Context) (from, to int, err error)
}

// dataFormat is the real formatStore.
type dataFormat struct{ data db.Data }

func (f dataFormat) Check(ctx context.Context, want int, init bool) error {
	switch {
	case want != 0:
		return db.CheckFormatIs(ctx, f.data, want)
	case init:
		return db.InitFormat(ctx, f.data)
	default:
		return db.CheckFormat(ctx, f.data)
	}
}

func (f dataFormat) Migrate(ctx context.Context) (from, to int, err error) {
	return db.Migrate(ctx, f.data)
}

// dispatch runs the command args, without the program name. It opens only what
// the command needs: the storage refuses data that has to be migrated.
func dispatch(ctx context.Context, args []string, openFormat func() (formatStore, error), openStorage func() (UserEmailManager, error),
	readPassword func() (string, error), in io.Reader, out io.Writer) error {
	if len(args) > 0 && args[0] == "version" {
		return runVersion(args[1:], out)
	}
	if len(args) > 0 && args[0] == "check-tls" {
		return checkTLS(args[1:])
	}
	if len(args) > 0 && (args[0] == "check-format" || args[0] == "migrate") {
		store, err := openFormat()
		if err != nil {
			return err
		}
		return runFormat(ctx, args, store, out)
	}
	if len(args) < 3 || args[0] != "user" && args[0] != "email" {
		return run(args, nil, readPassword, in, out) // explains the usage
	}
	storage, err := openStorage()
	if err != nil {
		return err
	}
	return run(args, storage, readPassword, in, out)
}

// checkTLS is for the container: it only replaces a working certificate by a pair
// that can be used.
func checkTLS(args []string) error {
	if len(args) != 2 {
		return errors.New("check-tls needs a certificate and a key")
	}
	if _, err := tls.LoadX509KeyPair(args[0], args[1]); err != nil {
		return fmt.Errorf("the TLS certificate can't be used: %w", err)
	}
	return nil
}

func runVersion(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("version", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return build.WriteVersion(out, "gostfixmanage", *asJSON)
}

// runFormat runs "check-format" and "migrate".
func runFormat(ctx context.Context, args []string, store formatStore, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("insufficient arguments")
	}
	check := args[0] == "check-format"
	expect, init := 0, false
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if check {
		flags.IntVar(&expect, "expect", 0, "")
		flags.BoolVar(&init, "init", false, "")
	}
	// Handled by config.LoadServiceConfig
	flags.Bool("useExternal", false, "")
	flags.String("secrets", "", "")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	expected := false
	flags.Visit(func(f *flag.Flag) { expected = expected || f.Name == "expect" })
	if expected && expect < 1 {
		return fmt.Errorf("invalid format %d", expect)
	}
	if expected && init {
		return errors.New("-init marks empty data with the format of this gostfix, it can't be used with -expect")
	}

	if check {
		return store.Check(ctx, expect, init)
	}
	from, to, err := store.Migrate(ctx)
	if err != nil {
		return err
	}
	if from == to {
		fmt.Fprintf(out, "The data has format %d already\n", to)
	} else {
		fmt.Fprintf(out, "The data was migrated from %d to %d\n", from, to)
	}
	return nil
}
