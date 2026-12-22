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
	"errors"
	"strings"
	"testing"
)

type fakeManager struct {
	addedUsers    []string
	removedUsers  []string
	addedEmails   [][2]string
	removedEmails [][2]string
	err           error
}

func (f *fakeManager) AddUser(user, password, fullName string) error {
	if f.err != nil {
		return f.err
	}
	f.addedUsers = append(f.addedUsers, user+":"+password)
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

	if err := run([]string{"user", "add", "alice@example.com"}, mgr, pw, &out); err != nil {
		t.Fatalf("user add failed: %v", err)
	}
	if len(mgr.addedUsers) != 1 || mgr.addedUsers[0] != "alice@example.com:secret123" {
		t.Errorf("addedUsers = %v", mgr.addedUsers)
	}

	if err := run([]string{"user", "rm", "alice@example.com"}, mgr, pw, &out); err != nil {
		t.Fatalf("user rm failed: %v", err)
	}
	if len(mgr.removedUsers) != 1 || mgr.removedUsers[0] != "alice@example.com" {
		t.Errorf("removedUsers = %v", mgr.removedUsers)
	}

	// Password read failure
	if err := run([]string{"user", "add", "bob@example.com"}, mgr, func() (string, error) {
		return "", errors.New("tty error")
	}, &out); err == nil {
		t.Error("expected error when password read fails")
	}

	// Storage error propagation
	mgr.err = errors.New("db down")
	if err := run([]string{"user", "rm", "alice@example.com"}, mgr, pw, &out); err == nil {
		t.Error("expected error when storage fails")
	}
}

func TestRunEmailCommands(t *testing.T) {
	mgr := &fakeManager{}
	var out bytes.Buffer

	if err := run([]string{"email", "add", "alice@example.com", "alias@example.com"}, mgr, nil, &out); err != nil {
		t.Fatalf("email add failed: %v", err)
	}
	if len(mgr.addedEmails) != 1 || mgr.addedEmails[0] != [2]string{"alice@example.com", "alias@example.com"} {
		t.Errorf("addedEmails = %v", mgr.addedEmails)
	}

	if err := run([]string{"email", "rm", "alice@example.com", "alias@example.com"}, mgr, nil, &out); err != nil {
		t.Fatalf("email rm failed: %v", err)
	}
	if len(mgr.removedEmails) != 1 || mgr.removedEmails[0] != [2]string{"alice@example.com", "alias@example.com"} {
		t.Errorf("removedEmails = %v", mgr.removedEmails)
	}

	// Missing email argument
	if err := run([]string{"email", "add", "alice@example.com"}, mgr, nil, &out); err == nil {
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
		if err := run(args, mgr, nil, &out); err == nil {
			t.Errorf("run(%v) should fail", args)
		}
		if !strings.Contains(out.String(), "Usage:") {
			t.Errorf("run(%v) should print usage, got %q", args, out.String())
		}
	}
}
