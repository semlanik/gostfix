package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"gostfix/common"
)

func TestSendingCommands(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		sending string
		output  string
	}{
		{
			name:    "forbid",
			args:    []string{"email", "forbid-sending", "alice@example.com", "info@example.com"},
			sending: "alice@example.com info@example.com false",
			output:  "info@example.com only receives mail now",
		},
		{
			name:    "allow",
			args:    []string{"email", "allow-sending", "Alice@Example.com", "Info@Example.com"},
			sending: "alice@example.com info@example.com true",
			output:  "info@example.com can send mail",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := &fakeManager{}
			var out bytes.Buffer
			if err := run(tt.args, storage, nil, nil, &out); err != nil {
				t.Fatalf("run failed: %v", err)
			}
			if len(storage.sending) != 1 || storage.sending[0] != tt.sending {
				t.Fatalf("sending = %v, want [%s]", storage.sending, tt.sending)
			}
			if !strings.Contains(out.String(), tt.output) {
				t.Fatalf("output %q does not contain %q", out.String(), tt.output)
			}
		})
	}
}

func TestSendingUnknownMailbox(t *testing.T) {
	t.Run("unknown mailbox", func(t *testing.T) {
		storage := &fakeManager{err: common.ErrUnknownMailbox}
		var out bytes.Buffer
		err := run([]string{"email", "forbid-sending", "alice@example.com", "info@example.com"}, storage, nil, nil, &out)
		if err == nil || !strings.Contains(err.Error(), "info@example.com doesn't belong to alice@example.com") {
			t.Fatalf("error = %v, want unknown mailbox error", err)
		}
		if out.Len() != 0 {
			t.Fatalf("output = %q, want empty", out.String())
		}
	})

	t.Run("other error", func(t *testing.T) {
		storage := &fakeManager{err: errors.New("no database")}
		var out bytes.Buffer
		err := run([]string{"email", "forbid-sending", "alice@example.com", "info@example.com"}, storage, nil, nil, &out)
		if !errors.Is(err, storage.err) {
			t.Fatalf("error = %v, want wrapped storage error", err)
		}
	})
}

func TestSendingNeedsAddress(t *testing.T) {
	storage := &fakeManager{}
	var out bytes.Buffer
	if err := run([]string{"email", "forbid-sending", "alice@example.com"}, storage, nil, nil, &out); err == nil {
		t.Fatal("run succeeded, want an error")
	}
	if len(storage.sending) != 0 {
		t.Fatalf("sending = %v, want empty", storage.sending)
	}
}

func TestSendingUsage(t *testing.T) {
	var out bytes.Buffer
	usage(&out)
	for _, want := range []string{
		"email forbid-sending <user> <email>",
		"email allow-sending <user> <email>",
		"in the settings",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("usage output %q does not contain %q", out.String(), want)
		}
	}
}
