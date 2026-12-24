package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func deliveryConfig(t *testing.T, mainIni, mainCF string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"vmailbox.lmdb": "x",
		"main.cf":       "mydomain = example.com\nvirtual_mailbox_maps = lmdb:" + dir + "/vmailbox\nvirtual_mailbox_domains = example.com\n" + mainCF,
		"main.ini":      "postfix_config = " + dir + "/main.cf\n" + mainIni,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "main.ini")
}

func TestDeliveryFromPostfix(t *testing.T) {
	for _, tt := range []struct {
		transport, port string
		wrong           bool
	}{
		{"", "", false},
		{"virtual_transport = gostfix:", "", false},
		{"virtual_transport = virtual", "", false},
		{"#virtual_transport = lmtp:inet:127.0.0.1:65202", "", false},
		{"virtual_transport = lmtp:inet:127.0.0.1:65202", "65202", false},
		{"virtual_transport=lmtp:inet:localhost:7000", "7000", false},
		{"virtual_transport = lmtp:[127.0.0.1]:7000", "7000", false},
		{"virtual_transport = lmtp:127.0.0.1:7000", "7000", false},
		{"virtual_transport = gostfix:\nvirtual_transport = lmtp:inet:127.0.0.1:7000", "7000", false}, // the last one counts
		{"virtual_transport = lmtp:", "", true},
		{"virtual_transport = lmtp", "", true},
		{"virtual_transport = lmtp:unix:private/lmtp", "", true},
		{"virtual_transport = lmtp:inet:127.0.0.1", "", true},
		{"virtual_transport = lmtp:inet:127.0.0.1:x", "", true},
		{"virtual_transport = lmtp:inet:127.0.0.1:0", "", true},
		{"virtual_transport = lmtp:inet:127.0.0.1:70000", "", true},
		{"virtual_transport = lmtp:inet:[::1]:7000", "", true}, // the server listens on 127.0.0.1
		{"virtual_transport = lmtp:inet:mail.example.com:7000", "", true},
	} {
		cfg, err := LoadConfig(deliveryConfig(t, "", tt.transport+"\n"))
		if tt.wrong {
			if err == nil || !strings.Contains(err.Error(), "virtual_transport") || !strings.Contains(err.Error(), "main.cf") {
				t.Errorf("%q: error = %v, want it to name virtual_transport and the file", tt.transport, err)
			}
			continue
		}
		if err != nil || cfg.LMTPPort != tt.port {
			t.Errorf("%q: %+v, %v, want port %q", tt.transport, cfg, err, tt.port)
		}
	}
}

func TestSASLPortFromPostfix(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for _, tt := range []struct {
		ini, path, port string
		warning         bool
	}{
		{"", "", "65201", false}, // it may be only in master.cf
		{"", "smtpd_sasl_path = inet:127.0.0.1:65201", "65201", false},
		{"", "smtpd_sasl_path = inet:localhost:7001", "7001", false},
		{"", "smtpd_sasl_path = private/auth", "65201", false},
		{"", "smtpd_sasl_path = inet:auth.example.com:7001", "65201", false}, // another server
		{"sasl_port = 65201\n", "smtpd_sasl_path = inet:127.0.0.1:65201", "65201", false},
		{"sasl_port = 9090\n", "smtpd_sasl_path = inet:127.0.0.1:7001", "7001", true},
		{"sasl_port = 9090\n", "", "65201", true},
	} {
		out.Reset()
		cfg, err := LoadConfig(deliveryConfig(t, tt.ini, tt.path+"\n"))
		if err != nil || cfg.SASLPort != tt.port {
			t.Errorf("%q, %q: %+v, %v, want port %s", tt.ini, tt.path, cfg, err, tt.port)
		}
		if got := strings.Contains(out.String(), "sasl_port"); got != tt.warning {
			t.Errorf("%q, %q: log %q", tt.ini, tt.path, out.String())
		}
	}
}

// Postfix has values without a name in continued lines.
func TestPostfixConfigWithContinuedLines(t *testing.T) {
	const command = "debugger_command =\n\t PATH=/bin:/usr/bin\n\t ddd $daemon_directory/$process_name $process_id & sleep 5\n"
	cfg, err := LoadConfig(deliveryConfig(t, "", command+"virtual_transport = lmtp:inet:127.0.0.1:7000\n"))
	if err != nil || cfg.LMTPPort != "7000" {
		t.Errorf("%+v, %v", cfg, err)
	}
}

func TestMailboxBase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cf")
	if _, err := MailboxBase(path); err == nil {
		t.Error("no error without main.cf, mail would be written to a wrong directory")
	}
	for content, want := range map[string]string{"": "/postfix", "virtual_mailbox_base = /home/vmail\n": "/home/vmail"} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if got, err := MailboxBase(path); err != nil || got != want {
			t.Errorf("%q: %q, %v, want %q", content, got, err, want)
		}
	}
}

// The rules of postconf(5), an INI file has others.
func TestLoadPostfix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cf")
	const content = `# comment
mynetworks = 127.0.0.0/8
  [::ffff:127.0.0.0]/104
  # comment between continued lines

  [::1]/128
virtual_transport =
	lmtp:inet:127.0.0.1:7000
virtual_mailbox_base=/home/vmail
recipient_delimiter = ;
smtpd_banner = $myhostname # "quoted" = text
mydomain = old.example.com
mydomain = example.com
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	postfix, err := LoadPostfix(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"mynetworks":           "127.0.0.0/8 [::ffff:127.0.0.0]/104 [::1]/128",
		"virtual_transport":    "lmtp:inet:127.0.0.1:7000",
		"virtual_mailbox_base": "/home/vmail",
		"recipient_delimiter":  ";",
		"smtpd_banner":         `$myhostname # "quoted" = text`,
		"mydomain":             "example.com",
	} {
		if postfix[key] != want {
			t.Errorf("%s = %q, want %q", key, postfix[key], want)
		}
	}
	for _, broken := range []string{"mydomain = example.com\nbroken\n", "= x\n", "  continues nothing\n"} {
		if _, err := ParsePostfix([]byte(broken)); err == nil {
			t.Errorf("%q: no error", broken)
		}
	}
	if len(postfix) != 6 {
		t.Errorf("%d settings: %q", len(postfix), postfix)
	}
}
