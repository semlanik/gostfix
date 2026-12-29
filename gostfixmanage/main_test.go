/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/db"
	"gostfix/internal/build"
)

type fakeManager struct {
	addedUsers    []string
	removedUsers  []string
	addedEmails   [][2]string
	removedEmails [][2]string
	fullName      string
	updated       string
	forced        string
	updateErr     error
	sending       []string // "user email true"
	err           error
}

func (f *fakeManager) AddUser(user, password, fullName string) error {
	if f.err != nil {
		return f.err
	}
	f.addedUsers = append(f.addedUsers, user+":"+password)
	f.fullName = fullName
	return nil
}

func (f *fakeManager) UpdateUser(user, password, fullName string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.updated = user + ":" + password + ":" + fullName
	return nil
}

func (f *fakeManager) ForceUpdateUser(user, password, fullName string) error {
	f.forced = user + ":" + password + ":" + fullName
	return nil
}

func (f *fakeManager) SetSending(user, email string, on bool) error {
	if f.err != nil {
		return f.err
	}
	f.sending = append(f.sending, fmt.Sprint(user, " ", email, " ", on))
	return nil
}

func (f *fakeManager) RemoveUser(user string) error {
	if f.err != nil {
		return f.err
	}
	f.removedUsers = append(f.removedUsers, user)
	return nil
}

func (f *fakeManager) AddEmail(user, email string) error {
	if f.err != nil {
		return f.err
	}
	f.addedEmails = append(f.addedEmails, [2]string{user, email})
	return nil
}

func (f *fakeManager) GetEmails(user string) ([]string, error) {
	var emails []string
	for _, pair := range f.addedEmails {
		if pair[0] == user {
			emails = append(emails, pair[1])
		}
	}
	return emails, nil
}

func (f *fakeManager) RemoveEmail(user, email string) error {
	if f.err != nil {
		return f.err
	}
	f.removedEmails = append(f.removedEmails, [2]string{user, email})
	return nil
}

func TestRunUserCommands(t *testing.T) {
	mgr := &fakeManager{}
	var out bytes.Buffer
	pw := func() (string, error) { return "secret123", nil }

	if err := run([]string{"user", "add", "alice@example.com"}, mgr, pw, strings.NewReader(""), &out); err != nil {
		t.Fatalf("user add failed: %v", err)
	}
	if len(mgr.addedUsers) != 1 || mgr.addedUsers[0] != "alice@example.com:secret123" {
		t.Errorf("addedUsers = %v", mgr.addedUsers)
	}

	if err := run([]string{"user", "rm", "alice@example.com"}, mgr, pw, strings.NewReader(""), &out); err != nil {
		t.Fatalf("user rm failed: %v", err)
	}
	if len(mgr.removedUsers) != 1 || mgr.removedUsers[0] != "alice@example.com" {
		t.Errorf("removedUsers = %v", mgr.removedUsers)
	}

	// Password read failure
	if err := run([]string{"user", "add", "bob@example.com"}, mgr, func() (string, error) {
		return "", errors.New("tty error")
	}, strings.NewReader(""), &out); err == nil {
		t.Error("expected error when password read fails")
	}

	// Storage error propagation
	mgr.err = errors.New("db down")
	if err := run([]string{"user", "rm", "alice@example.com"}, mgr, pw, strings.NewReader(""), &out); err == nil {
		t.Error("expected error when storage fails")
	}
}

func TestRunEmailCommands(t *testing.T) {
	mgr := &fakeManager{}
	var out bytes.Buffer

	if err := run([]string{"email", "add", "alice@example.com", "alias@example.com"}, mgr, nil, strings.NewReader(""), &out); err != nil {
		t.Fatalf("email add failed: %v", err)
	}
	if len(mgr.addedEmails) != 1 || mgr.addedEmails[0] != [2]string{"alice@example.com", "alias@example.com"} {
		t.Errorf("addedEmails = %v", mgr.addedEmails)
	}

	if err := run([]string{"email", "rm", "alice@example.com", "alias@example.com"}, mgr, nil, strings.NewReader(""), &out); err != nil {
		t.Fatalf("email rm failed: %v", err)
	}
	if len(mgr.removedEmails) != 1 || mgr.removedEmails[0] != [2]string{"alice@example.com", "alias@example.com"} {
		t.Errorf("removedEmails = %v", mgr.removedEmails)
	}

	// Missing email argument
	if err := run([]string{"email", "add", "alice@example.com"}, mgr, nil, strings.NewReader(""), &out); err == nil {
		t.Error("expected error for missing email arg")
	}
}

func TestRunInvalidArgs(t *testing.T) {
	mgr := &fakeManager{}
	for _, args := range [][]string{
		{},
		{"user"},
		{"unknown", "add", "x"},
		{"user", "nope", "x"},
		{"email", "nope", "x", "y"},
	} {
		var out bytes.Buffer
		if err := run(args, mgr, nil, strings.NewReader(""), &out); err == nil {
			t.Errorf("run(%v) should fail", args)
		}
		if !strings.Contains(out.String(), "Usage:") {
			t.Errorf("run(%v) should print usage, got %q", args, out.String())
		}
	}
}

func TestUserAddNonInteractive(t *testing.T) {
	mgr := &fakeManager{}
	var out bytes.Buffer
	args := []string{"user", "add", "alice@example.com", "-full-name", "Alice A", "-password-stdin", "-update-existing"}
	if err := run(args, mgr, nil, strings.NewReader("p@ss word\n"), &out); err != nil {
		t.Fatalf("user add failed: %v", err)
	}
	if len(mgr.addedUsers) != 1 || mgr.addedUsers[0] != "alice@example.com:p@ss word" || mgr.fullName != "Alice A" {
		t.Errorf("addedUsers = %v, fullName = %q", mgr.addedUsers, mgr.fullName)
	}

	if err := run(args, mgr, nil, strings.NewReader("\n"), &out); err == nil {
		t.Error("an empty password should be rejected")
	}
	if err := run([]string{"user", "add", "a@b.cd", "-nope"}, mgr, nil, strings.NewReader("x\n"), &out); err == nil {
		t.Error("an unknown flag should be rejected")
	}

	mgr.err = db.ErrUserExists
	if err := run(args, mgr, nil, strings.NewReader("secret123\n"), &out); err != nil {
		t.Errorf("-update-existing should accept an existing user: %v", err)
	}
	if mgr.updated != "alice@example.com:secret123:Alice A" {
		t.Errorf("updated = %q", mgr.updated)
	}
	if err := run(args[:len(args)-1], mgr, nil, strings.NewReader("secret123\n"), &out); err == nil {
		t.Error("an existing user should be an error without -update-existing")
	}
}

func TestUserAddLockMails(t *testing.T) {
	var out bytes.Buffer
	args := []string{"user", "add", "alice@example.com", "-password-stdin", "-update-existing"}

	mgr := &fakeManager{err: db.ErrUserExists, updateErr: common.ErrKeysLocked}
	err := run(args, mgr, nil, strings.NewReader("secret123\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "recovery key") || !strings.Contains(err.Error(), "-lock-mails") {
		t.Errorf("locked keys error = %v", err)
	}
	if mgr.forced != "" {
		t.Errorf("password was forced after refusal: %q", mgr.forced)
	}

	mgr = &fakeManager{err: db.ErrUserExists}
	out.Reset()
	if err := run(append(args, "-lock-mails"), mgr, nil, strings.NewReader("secret123\n"), &out); err != nil {
		t.Fatalf("forced update failed: %v", err)
	}
	if mgr.updated != "" || mgr.forced != "alice@example.com:secret123:" {
		t.Errorf("updated = %q, forced = %q", mgr.updated, mgr.forced)
	}
	if out.String() != "User alice@example.com already existed and was updated. The recovery key is needed to read encrypted mails\n" {
		t.Errorf("output = %q", out.String())
	}

	mgr = &fakeManager{}
	passwordRead := false
	err = run([]string{"user", "add", "alice@example.com", "-lock-mails"}, mgr, func() (string, error) {
		passwordRead = true
		return "secret123", nil
	}, strings.NewReader(""), &out)
	if err == nil || err.Error() != "-lock-mails needs -update-existing" || passwordRead {
		t.Errorf("error = %v, password read = %v", err, passwordRead)
	}

	mgr = &fakeManager{err: db.ErrUserExists, updateErr: errors.New("update failed")}
	err = run(args, mgr, nil, strings.NewReader("secret123\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "error updating user: update failed") {
		t.Errorf("other update error = %v", err)
	}
}

func TestEmailAddSkipExisting(t *testing.T) {
	mgr := &fakeManager{addedEmails: [][2]string{{"alice@example.com", "info@example.com"}}}
	var out bytes.Buffer
	if err := run([]string{"email", "add", "alice@example.com", "info@example.com", "-skip-existing"}, mgr, nil, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if len(mgr.addedEmails) != 1 {
		t.Errorf("an own email was added again: %v", mgr.addedEmails)
	}
	mgr.err = errors.New("email exists")
	if err := run([]string{"email", "add", "bob@example.com", "info@example.com", "-skip-existing"}, mgr, nil, strings.NewReader(""), &out); err == nil {
		t.Error("an email of another user should be an error")
	}
}

func TestVersionCommand(t *testing.T) {
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := dispatch(context.Background(), args,
			func() (formatStore, error) { t.Error("opened the format"); return nil, errors.New("no") },
			func() (UserEmailManager, error) { t.Error("opened the storage"); return nil, errors.New("no") },
			func() (string, error) { return "", nil }, strings.NewReader(""), &out)
		return out.String(), err
	}
	if out, err := run("version"); err != nil || out != "gostfixmanage "+build.ThisBuild().String()+fmt.Sprintf(", data format %d\n", build.DataFormat) {
		t.Errorf("%q, %v", out, err)
	}
	var b build.Build
	if out, err := run("version", "-json"); err != nil || json.Unmarshal([]byte(out), &b) != nil || b != build.ThisBuild() {
		t.Errorf("%q, %v", out, err)
	}
	for _, args := range [][]string{{"version", "now"}, {"version", "-x"}} {
		if out, err := run(args...); err == nil || out != "" {
			t.Errorf("%q: %q, %v", args, out, err)
		}
	}
}
