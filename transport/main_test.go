/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliver(t *testing.T) {
	dir := t.TempDir()

	msg1 := "From alice@example.com Mon Jan  1 00:00:00 2025\nSubject: One\n\nHello\n"
	if err := deliver(dir, "bob@example.com", strings.NewReader(msg1)); err != nil {
		t.Fatalf("first deliver failed: %v", err)
	}

	msg2 := "From carol@example.com Mon Jan  1 00:01:00 2025\nSubject: Two\n\nWorld\n"
	if err := deliver(dir, "bob@example.com", strings.NewReader(msg2)); err != nil {
		t.Fatalf("second deliver failed: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "bob@example.com"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != msg1+msg2 {
		t.Errorf("mailbox content = %q, want %q", string(got), msg1+msg2)
	}
}

func TestDeliverErrors(t *testing.T) {
	dir := t.TempDir()

	for _, bad := range []string{"", ".", "..", "../escape", "sub/mailbox", `sub\mailbox`} {
		if err := deliver(dir, bad, strings.NewReader("x")); err == nil {
			t.Errorf("deliver(%q) should fail", bad)
		}
	}

	if err := deliver(filepath.Join(dir, "missing"), "bob@example.com", strings.NewReader("x")); err == nil {
		t.Error("deliver to missing directory should fail")
	}
}

func TestDeliverEscapesSeparators(t *testing.T) {
	dir := t.TempDir()
	message := "From a@example.com Mon Jan  1 00:00:00 2025\nSubject: One\n\nFrom Alice\n>From Bob\nFrom\nFrom: x\n From y\n"
	if err := deliver(dir, "bob@example.com", strings.NewReader(message)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "bob@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	want := "From a@example.com Mon Jan  1 00:00:00 2025\nSubject: One\n\n>From Alice\n>>From Bob\n>From\nFrom: x\n From y\n"
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
