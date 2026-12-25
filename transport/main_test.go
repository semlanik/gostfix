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
	"syscall"
	"testing"

	"gostfix/vmailbox"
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

// Postfix tells where its configuration is, gostfix reads the same directory.
func TestRunWritesWhereGostfixReads(t *testing.T) {
	conf, mail := t.TempDir(), t.TempDir()
	t.Setenv("MAIL_CONFIG", conf)
	if code := run([]string{"bob@example.com"}, strings.NewReader("From a\n")); code != 75 {
		t.Errorf("without main.cf: exit code %d, want 75, which makes postfix try again", code)
	}
	if err := os.WriteFile(filepath.Join(conf, "main.cf"), []byte("virtual_mailbox_base = "+mail+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"bob@example.com"}, strings.NewReader("From a\n")); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if _, err := os.Stat(filepath.Join(mail, "bob@example.com")); err != nil {
		t.Error(err)
	}
	for name, tt := range map[string]struct {
		args []string
		want int
	}{
		"wrong usage":  {nil, 75},
		"invalid name": {[]string{"../bob"}, 67},
	} {
		if code := run(tt.args, strings.NewReader("From a\n")); code != tt.want {
			t.Errorf("%s: exit code %d, want %d", name, code, tt.want)
		}
	}
	if err := os.RemoveAll(mail); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"bob@example.com"}, strings.NewReader("From a\n")); code != 75 {
		t.Errorf("without the directory: exit code %d", code)
	}
}

// The disk is full: postfix repeats the mail, so nothing of it may stay.
func TestFailedWriteChangesNothing(t *testing.T) {
	defer func(original func(*os.File, []byte) (int, error)) { writeMail = original }(writeMail)
	dir := t.TempDir()
	const old, next = "From a\n\nold\n", "From b\n\nnew\n"
	if err := deliver(dir, "bob@example.com", strings.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	for name, result := range map[string]error{"an error": syscall.ENOSPC, "a short write": nil} {
		writeMail = func(f *os.File, data []byte) (int, error) {
			n, _ := f.Write(data[:5])
			return n, result
		}
		if err := deliver(dir, "bob@example.com", strings.NewReader(next)); err == nil {
			t.Errorf("%s isn't reported", name)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "bob@example.com")); string(got) != old {
			t.Errorf("after %s: %q", name, got)
		}
	}
}

func TestExtensions(t *testing.T) {
	const bob, shop = "bob@example.com", "bob+shop@example.com"
	for name, tt := range map[string]struct {
		mailboxes []string // in the map, nil: there is no map
		delimiter string
		address   string
		want      string // file, "": try again
	}{
		"only the short one": {[]string{bob}, "+", shop, bob},
		"both":               {[]string{bob, shop}, "+", shop, shop},
		"neither":            {[]string{"alice@example.com"}, "+", shop, ""},
		"no map":             {nil, "+", shop, ""},
		"no extension":       {nil, "+", bob, bob},
		"no extensions":      {nil, "", shop, shop},
		"capital letters":    {[]string{bob}, "+", "Bob+Shop@example.com", bob},
	} {
		t.Run(name, func(t *testing.T) {
			conf, mail := t.TempDir(), t.TempDir()
			t.Setenv("MAIL_CONFIG", conf)
			mainCF := "virtual_mailbox_base = " + mail + "\nvirtual_mailbox_maps = lmdb:" + conf + "/vmailbox\nrecipient_delimiter = " + tt.delimiter + "\n"
			if err := os.WriteFile(filepath.Join(conf, "main.cf"), []byte(mainCF), 0644); err != nil {
				t.Fatal(err)
			}
			if tt.mailboxes != nil {
				m := vmailbox.NewVMailboxLMDB()
				if err := m.Open(filepath.Join(conf, "vmailbox.lmdb")); err != nil {
					t.Fatal(err)
				}
				for _, mailbox := range tt.mailboxes {
					if err := m.Add(mailbox, bob); err != nil {
						t.Fatal(err)
					}
				}
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			}
			code := run([]string{tt.address}, strings.NewReader("From a\n"))
			files, _ := filepath.Glob(filepath.Join(mail, "*"))
			if tt.want == "" {
				if code != 75 || len(files) != 0 {
					t.Errorf("exit code %d, %q", code, files)
				}
			} else if code != 0 || len(files) != 1 || filepath.Base(files[0]) != tt.want {
				t.Errorf("exit code %d, %q, want %q", code, files, tt.want)
			}
		})
	}
}
