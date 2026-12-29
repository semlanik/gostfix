package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSendersChecked(t *testing.T) {
	const virtualMailboxMaps = "virtual_mailbox_maps = lmdb:/postfix/vmailbox\n"

	tests := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "same map",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/postfix/vmailbox\n",
			want: true,
		},
		{
			name: "comma separated maps",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/other, lmdb:/postfix/vmailbox\n",
			want: true,
		},
		{
			name: "space separated maps",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/other lmdb:/postfix/vmailbox\n",
			want: true,
		},
		{
			name: "continued map",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/other,\n lmdb:/postfix/vmailbox\n",
			want: true,
		},
		{
			name: "proxy map",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = proxy:lmdb:/postfix/vmailbox\n",
			want: true,
		},
		{
			name: "dollar variable",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = $virtual_mailbox_maps\n",
			want: true,
		},
		{
			name: "braced variable",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = ${virtual_mailbox_maps}\n",
			want: true,
		},
		{
			name: "parenthesized variable",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = $(virtual_mailbox_maps)\n",
			want: true,
		},
		{
			name: "no sender login maps",
			text: virtualMailboxMaps,
			want: false,
		},
		{
			name: "empty sender login maps",
			text: virtualMailboxMaps + "smtpd_sender_login_maps =\n",
			want: false,
		},
		{
			name: "other map",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/other\n",
			want: false,
		},
		{
			name: "different mailbox map",
			text: virtualMailboxMaps + "smtpd_sender_login_maps = lmdb:/postfix/vmailbox2\n",
			want: false,
		},
		{
			name: "no configuration",
			text: "",
			want: false,
		},
		{
			name: "empty maps",
			text: "virtual_mailbox_maps =\nsmtpd_sender_login_maps =\n",
			want: false,
		},
		{
			name: "reference to nothing",
			text: "smtpd_sender_login_maps = $virtual_mailbox_maps\n",
			want: false,
		},
		{
			name: "sender login maps without virtual mailbox maps",
			text: "smtpd_sender_login_maps = lmdb:/postfix/vmailbox\n",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			postfix, err := ParsePostfix([]byte(tt.text))
			if err != nil {
				t.Fatalf("ParsePostfix failed: %v", err)
			}
			if got := SendersChecked(postfix); got != tt.want {
				t.Errorf("SendersChecked() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSendersCheckedWarning(t *testing.T) {
	tests := []struct {
		name        string
		present     bool
		wantWarning bool
	}{
		{name: "missing sender login maps", wantWarning: true},
		{name: "sender login maps present", present: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			lmdbBase := filepath.Join(dir, "vmailbox")
			if err := os.WriteFile(lmdbBase+".lmdb", []byte("stub"), 0644); err != nil {
				t.Fatalf("write lmdb stub: %v", err)
			}

			postfixPath := filepath.Join(dir, "main.cf")
			postfixContent := "mydomain = example.com\n" +
				"virtual_mailbox_maps = lmdb:" + lmdbBase + "\n" +
				"virtual_mailbox_domains = example.com sub.example.com invalid_domain\n"
			if tt.present {
				postfixContent += "smtpd_sender_login_maps = lmdb:" + lmdbBase + "\n"
			}
			if err := os.WriteFile(postfixPath, []byte(postfixContent), 0644); err != nil {
				t.Fatalf("write main.cf: %v", err)
			}

			iniPath := filepath.Join(dir, "main.ini")
			iniContent := "postfix_config = " + postfixPath + "\n" +
				"registration_enabled = true\n" +
				"web_port = 65200\n" +
				"[web]\n" +
				"session_expire_time = 2h\n"
			if err := os.WriteFile(iniPath, []byte(iniContent), 0644); err != nil {
				t.Fatalf("write main.ini: %v", err)
			}

			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			if _, err := LoadConfig(iniPath); err != nil {
				t.Fatalf("LoadConfig failed: %v", err)
			}
			if tt.wantWarning && !strings.Contains(logs.String(), "smtpd_sender_login_maps") {
				t.Errorf("LoadConfig log = %q, want it to mention smtpd_sender_login_maps", logs.String())
			}
			if !tt.wantWarning && logs.Len() != 0 {
				t.Errorf("LoadConfig log = %q, want empty", logs.String())
			}
		})
	}
}
