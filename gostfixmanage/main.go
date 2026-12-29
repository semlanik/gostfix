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
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"gostfix/common"
	"gostfix/config"
	"gostfix/db"
	"gostfix/utils"
	"gostfix/vmailbox"

	"golang.org/x/term"
)

// UserEmailManager is the subset of db.Storage used by gostfixmanage.
type UserEmailManager interface {
	AddUser(user, password, fullName string) error
	UpdateUser(user, password, fullName string) error
	ForceUpdateUser(user, password, fullName string) error
	RemoveUser(user string) error
	AddEmail(user, email string) error
	RemoveEmail(user, email string) error
	GetEmails(user string) ([]string, error)
	SetSending(user, email string, on bool) error
}

func usage(out io.Writer) {
	fmt.Fprint(out, `Usage: gostfixmanage [type] [command] ...

Type:
	user - adds or removes user
	email - adds or removes email
	check-format - fails if this gostfix can't use the data
	migrate - converts the data to the format of this gostfix, everything else has to be stopped
	check-tls - fails if certificate and key can't be used together, needs neither configuration nor database
	version - prints the version of this gostfix, needs neither configuration nor database

Commands:
	add - adds record to gostfix database
	rm - removes record from gostfix database
	allow-sending - lets the user send mail with an email, new ones can
	forbid-sending - the email only receives then. The user can change it in the settings, too

Examples:
	gostfixmanage user add <email> [-full-name <name>] [-password-stdin] [-update-existing] [-lock-mails]
	gostfixmanage email add <user> <email> [-skip-existing]
	gostfixmanage email forbid-sending <user> <email>
	gostfixmanage email allow-sending <user> <email>
	gostfixmanage check-format [-init | -expect <format>]
	gostfixmanage migrate
	gostfixmanage check-tls <certificate> <key>
	gostfixmanage version [-json]
`)
}

const mainConfig = "data/main.ini"

func main() {
	readPassword := func() (string, error) {
		fmt.Print("Password:")
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Print("\n")
		if err != nil {
			return "", err
		}
		return string(password), nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dispatch(ctx, os.Args[1:], openFormat, openStorage, readPassword, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// databaseConfig takes the same address as the server: the external one only with
// "useExternal" or -useExternal.
func databaseConfig(manage config.Manage) (config.DatabaseConfig, error) {
	serviceConfig, err := config.LoadServiceConfig(manage.ServiceConfig, os.Args)
	if err != nil {
		return config.DatabaseConfig{}, fmt.Errorf("error loading config: %w", err)
	}
	cfg, ok := serviceConfig.Databases["gostfix"]
	if !ok {
		return cfg, errors.New("error: database configuration 'gostfix' not found")
	}
	return cfg, nil
}

func openStorage() (UserEmailManager, error) {
	manage, err := config.LoadManage(mainConfig)
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}
	cfg, err := databaseConfig(manage)
	if err != nil {
		return nil, err
	}
	opts, err := storageOptions(manage, os.Stderr)
	if err != nil {
		return nil, err
	}
	storage, err := db.NewStorage(cfg, opts...)
	if err != nil {
		return nil, fmt.Errorf("error connecting to database: %w", err)
	}
	return storage, nil
}

// storageOptions makes the storage change the same files as the server does.
func storageOptions(manage config.Manage, warnings io.Writer) ([]db.StorageOption, error) {
	opts := []db.StorageOption{
		db.WithSingleMailbox(manage.MailboxMode == config.MailboxModeSingle),
		db.WithAttachmentsPath(manage.Attachments),
	}
	if !utils.DirectoryExists(manage.Attachments) {
		fmt.Fprintf(warnings, "Warning: the attachments directory %s doesn't exist, attachments of removed mails can't be deleted\n", manage.Attachments)
	}
	if utils.DirectoryExists(manage.MailDir) {
		opts = append(opts, db.WithVMailboxBase(manage.MailDir))
	}
	if manage.MailboxMap != "" {
		addresses := vmailbox.NewVMailboxLMDB()
		if err := addresses.Open(manage.MailboxMap); err != nil {
			return nil, fmt.Errorf("error opening %s, postfix takes the known addresses from it: %w", manage.MailboxMap, err)
		}
		opts = append(opts, db.WithVMailbox(addresses)) // open until the program ends
	}
	return opts, nil
}

// openFormat needs the complete configuration: a check that doesn't know the
// mail directory would accept too much.
func openFormat() (formatStore, error) {
	manage, err := config.LoadManage(mainConfig)
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}
	cfg, err := databaseConfig(manage)
	if err != nil {
		return nil, err
	}
	mail, attachments, err := config.LoadDataDirs(mainConfig)
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}
	database, err := db.Connect(cfg)
	if err != nil {
		return nil, fmt.Errorf("error connecting to database: %w", err)
	}
	return dataFormat{db.Data{DB: database, MailDir: mail, Attachments: attachments}}, nil
}

// addOptions are the optional flags following the positional arguments of "add".
type addOptions struct {
	fullName      string
	passwordStdin bool
	// updateExisting sets password and name of a user that already exists.
	updateExisting bool
	// lockMails sets a password that doesn't open the encrypted mails of the user.
	lockMails bool
	// skipExisting accepts an email that already belongs to the user.
	skipExisting bool
}

func parseAddOptions(args []string) (addOptions, error) {
	var opts addOptions
	flags := flag.NewFlagSet("add", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.fullName, "full-name", "", "")
	flags.BoolVar(&opts.passwordStdin, "password-stdin", false, "")
	flags.BoolVar(&opts.updateExisting, "update-existing", false, "")
	flags.BoolVar(&opts.lockMails, "lock-mails", false, "")
	flags.BoolVar(&opts.skipExisting, "skip-existing", false, "")
	// Handled by config.LoadServiceConfig
	flags.Bool("useExternal", false, "")
	flags.String("secrets", "", "")
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if flags.NArg() > 0 {
		return opts, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return opts, nil
}

func readPasswordLine(in io.Reader) (string, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return "", errors.New("empty password")
	}
	return line, nil
}

func run(args []string, storage UserEmailManager, readPassword func() (string, error), in io.Reader, out io.Writer) error {
	if len(args) < 3 {
		usage(out)
		return errors.New("insufficient arguments")
	}

	switch args[0] {
	case "user":
		return manageUsers(args[1:], storage, readPassword, in, out)
	case "email":
		return manageEmails(args[1:], storage, out)
	default:
		usage(out)
		return fmt.Errorf("unknown type %q", args[0])
	}
}

// newAddress returns the address as login and delivery look for it.
func newAddress(address string) (string, error) {
	address = strings.ToLower(address)
	if !utils.ValidMailbox(address) {
		return "", fmt.Errorf("%q isn't a valid email address", address)
	}
	return address, nil
}

func manageUsers(args []string, storage UserEmailManager, readPassword func() (string, error), in io.Reader, out io.Writer) error {
	if len(args) < 2 {
		usage(out)
		return errors.New("insufficient user arguments")
	}

	switch args[0] {
	case "add":
		opts, err := parseAddOptions(args[2:])
		if err != nil {
			return err
		}
		user, err := newAddress(args[1])
		if err != nil {
			return err
		}
		if opts.lockMails && !opts.updateExisting {
			return errors.New("-lock-mails needs -update-existing")
		}
		if opts.passwordStdin {
			readPassword = func() (string, error) { return readPasswordLine(in) }
		}
		password, err := readPassword()
		if err != nil {
			return fmt.Errorf("error reading password: %w", err)
		}
		if !utils.ValidPassword(password) {
			return fmt.Errorf("the password must have %d to %d bytes", utils.MinPassword, utils.MaxPassword)
		}
		if err := storage.AddUser(user, password, opts.fullName); err != nil {
			if opts.updateExisting && errors.Is(err, db.ErrUserExists) {
				if opts.lockMails {
					err = storage.ForceUpdateUser(user, password, opts.fullName)
				} else {
					err = storage.UpdateUser(user, password, opts.fullName)
				}
				if err != nil {
					if errors.Is(err, common.ErrKeysLocked) {
						return fmt.Errorf("%s has encrypted mailboxes: with a new password their mails can only be read again after the user has entered the recovery key in the settings of the web interface. Nothing was changed. Repeat it with -lock-mails to set the password anyway", user)
					}
					return fmt.Errorf("error updating user: %w", err)
				}
				if opts.lockMails {
					fmt.Fprintf(out, "User %s already existed and was updated. The recovery key is needed to read encrypted mails\n", user)
				} else {
					fmt.Fprintf(out, "User %s already existed and was updated\n", user)
				}
				return nil
			}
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
		opts, err := parseAddOptions(args[3:])
		if err != nil {
			return err
		}
		email, err := newAddress(args[2])
		if err != nil {
			return err
		}
		if opts.skipExisting {
			emails, err := storage.GetEmails(args[1])
			if err != nil {
				return fmt.Errorf("error reading emails of %s: %w", args[1], err)
			}
			if slices.Contains(emails, email) {
				fmt.Fprintf(out, "Email %s already belongs to %s\n", email, args[1])
				return nil
			}
		}
		if err := storage.AddEmail(args[1], email); err != nil {
			return fmt.Errorf("error adding email: %w", err)
		}
		return nil
	case "rm":
		if err := storage.RemoveEmail(args[1], args[2]); err != nil {
			return fmt.Errorf("error removing email: %w", err)
		}
		return nil
	case "allow-sending", "forbid-sending":
		user, email, on := strings.ToLower(args[1]), strings.ToLower(args[2]), args[0] == "allow-sending"
		if err := storage.SetSending(user, email, on); err != nil {
			if errors.Is(err, common.ErrUnknownMailbox) {
				return fmt.Errorf("%s doesn't belong to %s", email, user)
			}
			return fmt.Errorf("error changing email: %w", err)
		}
		if on {
			fmt.Fprintf(out, "%s can send mail\n", email)
		} else {
			fmt.Fprintf(out, "%s only receives mail now\n", email)
		}
		return nil
	default:
		usage(out)
		return fmt.Errorf("unknown email command %q", args[0])
	}
}
