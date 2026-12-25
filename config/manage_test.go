package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadManage(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	postfix := write("main.cf", "virtual_mailbox_base = /missing/mail\nvirtual_mailbox_maps = lmdb:"+dir+"/vmailbox\n")
	defaults := Manage{MailboxMode: MailboxModeMultiple, ServiceConfig: "data/gostfix.json", Attachments: "attachments"}
	check := func(path string, want Manage) {
		t.Helper()
		if got, err := LoadManage(path); err != nil || got != want {
			t.Errorf("%+v, %v, want %+v", got, err, want)
		}
	}
	check(filepath.Join(dir, "none.ini"), defaults)
	check(write("empty.ini", ""), defaults)

	full := write("main.ini", "mailbox_mode = single\nservice_config = other.json\nattachments_path = /files\npostfix_config = "+postfix+"\n")
	want := Manage{MailboxMode: MailboxModeSingle, ServiceConfig: "other.json", MailDir: "/missing/mail", Attachments: "/files"}
	check(full, want) // the map doesn't exist yet
	want.MailboxMap = write("vmailbox.lmdb", "")
	check(full, want)

	for _, content := range []string{"mailbox_mode = none\n", "postfix_config = " + dir + "/none.cf\n"} {
		if _, err := LoadManage(write("broken.ini", content)); err == nil {
			t.Errorf("%q: no error", content)
		}
	}
}

func TestStripExtension(t *testing.T) {
	for _, tt := range []struct{ address, delimiters, want string }{
		{"bob+shop@example.com", "+", "bob@example.com"},
		{"bob+shop@example.com", "", "bob+shop@example.com"},
		{"bob+shop@example.com", "-", "bob+shop@example.com"},
		{"bob-a+b@example.com", "+-", "bob@example.com"},
		{"bob+a+b@example.com", "+", "bob@example.com"},
		{"bob+@example.com", "+", "bob@example.com"},
		{"+bob@example.com", "+", "+bob@example.com"},
		{"bob@my-example.com", "-", "bob@my-example.com"},
		{"bob", "+", "bob"},
	} {
		if got := StripExtension(tt.address, tt.delimiters); got != tt.want {
			t.Errorf("StripExtension(%q, %q) = %q, want %q", tt.address, tt.delimiters, got, tt.want)
		}
	}
}

func TestPostfixLimits(t *testing.T) {
	for content, want := range map[string]int64{"": 10240000, "message_size_limit = 0\n": 0, "message_size_limit = 26214400\nrecipient_delimiter = +-\n": 26214400} {
		cfg, err := LoadConfig(deliveryConfig(t, "", content))
		if err != nil || cfg.MessageSizeLimit != want {
			t.Errorf("%q: %+v, %v", content, cfg, err)
		}
		if err == nil && want > 10240000 && cfg.RecipientDelimiter != "+-" {
			t.Errorf("delimiter = %q", cfg.RecipientDelimiter)
		}
	}
	if _, err := LoadConfig(deliveryConfig(t, "", "message_size_limit = much\n")); err == nil {
		t.Error("no error for a limit that isn't a number")
	}
}
