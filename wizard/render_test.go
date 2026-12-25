package wizard

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gostfix/config"
)

func TestRenderMainIni(t *testing.T) {
	o := testOptions(t)
	got, err := RenderMainIni(o)
	if err != nil {
		t.Fatalf("RenderMainIni: %v", err)
	}
	want := `web_port = 65200
postfix_config = /etc/postfix/main.cf
service_config = data/gostfix.json
attachments_path = /postfix/attachments
registration_enabled = false
mailbox_mode = single
mailbox_encryption = allowed

[web]
session_expire_time = 24h
tls_cert = /run/gostfix/tls/cert.pem
tls_key = /run/gostfix/tls/key.pem
`
	if string(got) != want {
		t.Errorf("RenderMainIni output:\n%s\nwant:\n%s", got, want)
	}
	for _, secret := range []string{o.Mongo.Password, o.User.Password} {
		if strings.Contains(string(got), secret) {
			t.Errorf("RenderMainIni contains a credential")
		}
	}
}

func TestRenderServiceConfig(t *testing.T) {
	tests := []struct {
		name     string
		mode     MongoMode
		host     string
		port     int
		wantHost string
		wantPort int
	}{
		{"container", MongoContainer, "", 0, serviceMongo, 27017},
		{"external", MongoExternal, "db.example.com", 27018, "db.example.com", 27018},
		{"localhost", MongoExternal, "LOCALHOST", 27019, "host.docker.internal", 27019},
		{"ipv4 loopback", MongoExternal, "127.0.0.1", 27020, "host.docker.internal", 27020},
		{"ipv6 loopback", MongoExternal, "::1", 27021, "host.docker.internal", 27021},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := testOptions(t)
			o.Mongo.Mode = tt.mode
			o.Mongo.Host = tt.host
			o.Mongo.Port = tt.port
			o.Mongo.User = "mongo-user"
			host, port, rewritten := o.mongoAddress()
			if host != tt.wantHost || port != tt.wantPort || rewritten != (tt.wantHost == "host.docker.internal") {
				t.Errorf("mongoAddress = %s, %d, %v", host, port, rewritten)
			}
			got, err := RenderServiceConfig(o)
			if err != nil {
				t.Fatalf("RenderServiceConfig: %v", err)
			}
			var sc config.ServiceConfig
			if err := json.Unmarshal(got, &sc); err != nil {
				t.Fatalf("invalid service config: %v", err)
			}
			db := sc.Databases["gostfix"]
			if db.Type != "mongodb" {
				t.Errorf("database type = %q", db.Type)
			}
			if db.Internal.Host != tt.wantHost || db.Internal.Port != uint16(tt.wantPort) {
				t.Errorf("internal server = %s:%d, want %s:%d", db.Internal.Host, db.Internal.Port, tt.wantHost, tt.wantPort)
			}
			if db.External.Host != tt.wantHost || db.External.Port != uint16(tt.wantPort) {
				t.Errorf("external server = %s:%d, want %s:%d", db.External.Host, db.External.Port, tt.wantHost, tt.wantPort)
			}
			for _, secret := range []string{o.Mongo.Password, o.Mongo.User, o.User.Password} {
				if strings.Contains(string(got), secret) {
					t.Errorf("RenderServiceConfig contains a credential")
				}
			}
		})
	}
}

func TestRenderPostfixMain(t *testing.T) {
	o := testOptions(t)
	got, err := RenderPostfixMain(o)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(got), "\n"), "\n") {
		name, value, ok := strings.Cut(line, " =")
		if !ok {
			t.Fatalf("not a parameter: %q", line)
		}
		values[name] = strings.TrimSpace(value)
	}
	for name, want := range map[string]string{
		"myhostname":              "mail.example.com",
		"mydomain":                "example.com",
		"virtual_mailbox_domains": "example.com",
		"mydestination":           "",
		"alias_maps":              "",
		// Anything wider makes the server an open relay for the Docker network.
		"mynetworks":                          "127.0.0.0/8",
		"smtpd_relay_restrictions":            "permit_mynetworks,reject_unauth_destination",
		"smtpd_tls_auth_only":                 "yes",
		"smtpd_sasl_path":                     "inet:127.0.0.1:65201",
		"virtual_transport":                   "lmtp:inet:127.0.0.1:65202",
		"virtual_mailbox_maps":                "lmdb:/postfix/vmailbox",
		"maillog_file":                        "/dev/stdout",
		"smtpd_tls_cert_file":                 "/etc/postfix/tls/cert.pem",
		"always_add_missing_headers":          "yes",
		"gostfix_destination_recipient_limit": "1",
		"alias_database":                      "",
		"local_recipient_maps":                "",
		"inet_interfaces":                     "all",
		"inet_protocols":                      "ipv4",
		"virtual_mailbox_base":                "/postfix",
		"smtpd_tls_key_file":                  "/etc/postfix/tls/key.pem",
		"smtpd_tls_security_level":            "may",
		"smtp_tls_security_level":             "may",
		"smtpd_sender_login_maps":             "lmdb:/postfix/vmailbox",
		"smtpd_sasl_type":                     "dovecot",
		"smtpd_sasl_security_options":         "noanonymous",
		"smtpd_recipient_restrictions":        "permit_mynetworks,reject_unauth_destination,reject_unlisted_recipient",
	} {
		if value, ok := values[name]; !ok || value != want {
			t.Errorf("%s = %q (present: %v), want %q", name, value, ok, want)
		}
	}
	if len(values) != 40 {
		t.Errorf("%d parameters, want 40", len(values))
	}
}

// Everything that the wizard sets has the same value in the templates.
func TestPostfixTemplates(t *testing.T) {
	o := testOptions(t)
	o.Hostname, o.Domain = "mail.example.com", "example.com"
	mainCf, err1 := RenderPostfixMain(o)
	template, err2 := os.ReadFile("../templates/postfix/main.cf")
	want, err3 := config.ParsePostfix(mainCf)
	got, err4 := config.ParsePostfix(template)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
	shared := func(name string) bool {
		return strings.HasPrefix(name, "smtp") || strings.HasPrefix(name, "virtual_") || strings.HasPrefix(name, "lmtp_") || strings.HasPrefix(name, "gostfix_") || name == "message_size_limit"
	}
	for name := range want {
		if _, ok := got[name]; !ok && shared(name) && name != "smtp_tls_CAfile" { // there is no such file outside the container
			t.Errorf("the template has no %s", name)
		}
	}
	for name, value := range got {
		if shared(name) {
			if name != "virtual_transport" && value != want[name] {
				t.Errorf("%s = %q, the wizard writes %q", name, value, want[name])
			}
		}
	}
	if got["virtual_transport"] != "gostfix:" || got["smtpd_sender_login_maps"] == "" || got["sendmail_path"] != "/usr/sbin/sendmail" {
		t.Errorf("template: %q", got)
	}
	services := func(data []byte) string {
		var b strings.Builder
		for line := range strings.Lines(string(data)) {
			if fields := strings.Fields(line); len(fields) > 0 && !strings.HasPrefix(fields[0], "#") {
				b.WriteString(strings.Join(fields, " ") + "\n")
			}
		}
		_, submission, _ := strings.Cut(b.String(), "submission inet")
		submission, _, _ = strings.Cut(submission, " unix ")
		_, transport, _ := strings.Cut(b.String(), "gostfix unix")
		return submission[:strings.LastIndex(submission, "\n")] + "\n" + transport
	}
	master, err := os.ReadFile("../templates/postfix/master.cf")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := services(master), services(masterCF); got != want {
		t.Errorf("master.cf:\n%s\nthe wizard writes\n%s", got, want)
	}
}

func TestRenderPostfixMaster(t *testing.T) {
	got, err := RenderPostfixMaster(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\nsmtp      inet", "\nsubmission inet", "\npostlog   unix-dgram", "\ngostfix   unix", "smtpd_tls_security_level=encrypt",
		"flags=DFORhu user=gostfix argv=/gostfix/bin/transport ${recipient}",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("master.cf misses %q", want)
		}
	}
	// Port 25 is for other servers. Users may only send with their own addresses.
	smtp, submission, _ := strings.Cut(string(got), "\nsubmission inet")
	if strings.Contains(smtp, "sasl") || !strings.Contains(submission, "-o smtpd_sasl_auth_enable=yes") ||
		!strings.Contains(submission, "-o smtpd_sender_restrictions=reject_sender_login_mismatch,reject_unlisted_sender") {
		t.Errorf("sign-in and sender checks belong to submission only:\n%s", got)
	}
	got[0] = 'X'
	if again, _ := RenderPostfixMaster(testOptions(t)); again[0] == 'X' {
		t.Error("the embedded file is shared with the caller")
	}
}

// The real loader has to understand the rendered files. Paths of the container
// are replaced by temporary ones.
func TestRenderedConfigLoads(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	o := testOptions(t)
	o.MailboxMode = MailboxMultiple
	o.ForbidEncryption = true
	mainIni, err1 := RenderMainIni(o)
	mainCf, err2 := RenderPostfixMain(o)
	service, err3 := RenderServiceConfig(o)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}

	write("vmailbox.lmdb", "")
	cf := strings.ReplaceAll(string(mainCf), "lmdb:/postfix/vmailbox", "lmdb:"+filepath.Join(dir, "vmailbox"))
	cf = strings.ReplaceAll(cf, "virtual_mailbox_base = /postfix", "virtual_mailbox_base = "+dir)
	ini := strings.ReplaceAll(string(mainIni), "/etc/postfix/main.cf", write("main.cf", cf))
	cfg, err := config.LoadConfig(write("main.ini", ini))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MyDomain != "example.com" || !slices.Equal(cfg.VMailboxDomains, []string{"example.com"}) || cfg.VMailboxBase != dir {
		t.Errorf("domains: %+v", cfg)
	}
	if cfg.WebPort != "65200" || cfg.SASLPort != "65201" || cfg.AttachmentsPath != "/postfix/attachments" || cfg.RegistrationEnabled {
		t.Errorf("services: %+v", cfg)
	}
	if cfg.MailboxMode != config.MailboxModeMultiple || !cfg.EncryptionForbidden || cfg.WebTLSCert != "/run/gostfix/tls/cert.pem" || cfg.WebTLSKey != "/run/gostfix/tls/key.pem" {
		t.Errorf("mode and TLS: %+v", cfg)
	}

	write("dbuser", "root")
	write("dbpassword", "p@ss")
	sc, err := config.LoadServiceConfig(write("gostfix.json", string(service)), []string{"x", "-secrets", dir})
	if err != nil {
		t.Fatal(err)
	}
	if uri := sc.Databases["gostfix"].GetURI(); uri != "mongodb://root:p%40ss@mongo:27017" {
		t.Errorf("URI = %q", uri)
	}
}
