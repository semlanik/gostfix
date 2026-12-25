/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package config

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadConfig_LMDBAndDefaults(t *testing.T) {
	dir := t.TempDir()
	lmdbBase := filepath.Join(dir, "vmailbox")
	if err := os.WriteFile(lmdbBase+".lmdb", []byte("stub"), 0644); err != nil {
		t.Fatalf("write lmdb stub: %v", err)
	}

	postfixPath := filepath.Join(dir, "main.cf")
	postfixContent := "mydomain = example.com\n" +
		"virtual_mailbox_maps = lmdb:" + lmdbBase + "\n" +
		"virtual_mailbox_domains = example.com sub.example.com invalid_domain\n"
	if err := os.WriteFile(postfixPath, []byte(postfixContent), 0644); err != nil {
		t.Fatalf("write main.cf: %v", err)
	}

	iniPath := filepath.Join(dir, "main.ini")
	iniContent := "postfix_config = " + postfixPath + "\n" +
		"registration_enabled = true\n" +
		"[web]\n" +
		"session_expire_time = 2h\n"
	if err := os.WriteFile(iniPath, []byte(iniContent), 0644); err != nil {
		t.Fatalf("write main.ini: %v", err)
	}

	cfg, err := LoadConfig(iniPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.WebPort != "65200" {
		t.Errorf("WebPort = %q, want 65200", cfg.WebPort)
	}
	if cfg.SASLPort != "65201" {
		t.Errorf("SASLPort = %q, want 65201", cfg.SASLPort)
	}
	if cfg.MyDomain != "example.com" {
		t.Errorf("MyDomain = %q, want example.com", cfg.MyDomain)
	}
	if cfg.VMailboxMaps != lmdbBase+".lmdb" {
		t.Errorf("VMailboxMaps = %q, want %q", cfg.VMailboxMaps, lmdbBase+".lmdb")
	}
	if len(cfg.VMailboxDomains) != 2 {
		t.Errorf("VMailboxDomains = %v, want 2 valid domains", cfg.VMailboxDomains)
	}
	if !cfg.RegistrationEnabled {
		t.Error("RegistrationEnabled = false, want true")
	}
	if cfg.WebSessionExpireTime != 2*time.Hour {
		t.Errorf("WebSessionExpireTime = %v, want 2h", cfg.WebSessionExpireTime)
	}
	if cfg.AttachmentsPath != "attachments" {
		t.Errorf("AttachmentsPath = %q, want attachments", cfg.AttachmentsPath)
	}
	if cfg.ServiceConfigPath != defaultServiceConfigPath {
		t.Errorf("ServiceConfigPath = %q, want %q", cfg.ServiceConfigPath, defaultServiceConfigPath)
	}
}

func TestLoadConfig_DefaultsAndValidationErrors(t *testing.T) {
	dir := t.TempDir()
	baseDir := filepath.Join(dir, "vmail")
	if err := os.Mkdir(baseDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mapBase := filepath.Join(dir, "vmailbox")
	for _, end := range []string{".lmdb", ".db"} {
		if err := os.WriteFile(mapBase+end, []byte("stub"), 0644); err != nil {
			t.Fatalf("write map stub: %v", err)
		}
	}

	postfixPath := filepath.Join(dir, "main.cf")
	postfixContent := "virtual_mailbox_base = " + baseDir + "\n" +
		"virtual_mailbox_maps = lmdb:" + mapBase + "\n" +
		"virtual_mailbox_domains = example.org\n"
	if err := os.WriteFile(postfixPath, []byte(postfixContent), 0644); err != nil {
		t.Fatalf("write main.cf: %v", err)
	}

	iniPath := filepath.Join(dir, "main.ini")
	iniContent := "web_port = 8080\npostfix_config = " + postfixPath + "\n" +
		"[intial_setup]\nenabled = true\npassword = supersecret\n"
	if err := os.WriteFile(iniPath, []byte(iniContent), 0644); err != nil {
		t.Fatalf("write main.ini: %v", err)
	}

	cfg, err := LoadConfig(iniPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.MyDomain != "localhost" {
		t.Errorf("MyDomain = %q, want localhost default", cfg.MyDomain)
	}
	if cfg.WebPort != "8080" || cfg.SASLPort != "65201" {
		t.Errorf("unexpected ports: web=%q sasl=%q", cfg.WebPort, cfg.SASLPort)
	}
	if cfg.WebSessionExpireTime != 24*time.Hour {
		t.Errorf("default WebSessionExpireTime = %v, want 24h", cfg.WebSessionExpireTime)
	}

	// Postfix would never learn about new addresses.
	hashPostfix := filepath.Join(dir, "hash.cf")
	if err := os.WriteFile(hashPostfix, []byte(strings.Replace(postfixContent, "lmdb:", "hash:", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	hashIni := filepath.Join(dir, "hash.ini")
	if err := os.WriteFile(hashIni, []byte("postfix_config = "+hashPostfix+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(hashIni); err == nil || !strings.Contains(err.Error(), "lmdb:") || !strings.Contains(err.Error(), "virtual_transport") {
		t.Errorf("hash: map: %v", err)
	}

	// Missing main.ini
	if _, err := LoadConfig(filepath.Join(dir, "nonexistent.ini")); err == nil {
		t.Error("expected error for missing ini")
	}

	// Missing postfix config
	missingPostfix := filepath.Join(dir, "missing_postfix.ini")
	if err := os.WriteFile(missingPostfix, []byte("postfix_config = /no/such/file\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(missingPostfix); err == nil {
		t.Error("expected error for missing postfix config")
	}
}

func TestSetAndGetConfigInstance(t *testing.T) {
	custom := &GostfixConfig{MyDomain: "unit.test", WebPort: "12345"}
	SetConfigInstance(custom)
	t.Cleanup(func() { SetConfigInstance(nil) })

	if got := ConfigInstance(); got != custom {
		t.Fatalf("ConfigInstance() = %v, want %v", got, custom)
	}
}

func TestLoadServiceConfigAndGetURI(t *testing.T) {
	dir := t.TempDir()
	secretsDir := filepath.Join(dir, "secrets")
	if err := os.Mkdir(secretsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "dbuser"), []byte("admin\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "dbpassword"), []byte("s3cr3t\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfgJSON := `{
		"useExternal": false,
		"databases": {
			"gostfix": {
				"type": "mongodb",
				"internal": {"host": "mongo-internal", "port": 27017},
				"external": {"host": "127.0.0.1", "port": 63017}
			}
		}
	}`
	cfgPath := filepath.Join(dir, "gostfix.json")
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0644); err != nil {
		t.Fatal(err)
	}

	sc, err := LoadServiceConfig(cfgPath, []string{"prog", "-secrets", secretsDir})
	if err != nil {
		t.Fatalf("LoadServiceConfig: %v", err)
	}
	dbCfg := sc.Databases["gostfix"]
	if got := dbCfg.GetURI(); got != "mongodb://admin:s3cr3t@mongo-internal:27017" {
		t.Errorf("internal GetURI() = %q", got)
	}

	scExt, err := LoadServiceConfig(cfgPath, []string{"prog", "-useExternal", "-secrets", secretsDir})
	if err != nil {
		t.Fatalf("LoadServiceConfig external: %v", err)
	}
	if got := scExt.Databases["gostfix"].GetURI(); got != "mongodb://admin:s3cr3t@127.0.0.1:63017" {
		t.Errorf("external GetURI() = %q", got)
	}

	// No credentials should omit '@'
	noCred := DatabaseConfig{
		Type:     "mongodb",
		Internal: DatabaseServerConfig{Host: "localhost", Port: 27017},
	}
	if got := noCred.GetURI(); got != "mongodb://localhost:27017" {
		t.Errorf("no-cred GetURI() = %q, want mongodb://localhost:27017", got)
	}

	// User only without password
	userOnly := DatabaseConfig{
		Type:     "mongodb",
		User:     "bob",
		Internal: DatabaseServerConfig{Host: "localhost", Port: 27017},
	}
	if got := userOnly.GetURI(); got != "mongodb://bob@localhost:27017" {
		t.Errorf("user-only GetURI() = %q, want mongodb://bob@localhost:27017", got)
	}

	// Error cases
	if _, err := LoadServiceConfig(filepath.Join(dir, "missing.json"), nil); err == nil {
		t.Error("expected error for missing service config file")
	}
	badJSON := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badJSON, []byte("{invalid"), 0644)
	if _, err := LoadServiceConfig(badJSON, nil); err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestMailboxModeAndWebTLS(t *testing.T) {
	dir := t.TempDir()
	lmdb := filepath.Join(dir, "vmailbox")
	postfix := filepath.Join(dir, "main.cf")
	iniPath := filepath.Join(dir, "main.ini")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(lmdb+".lmdb", "")
	write(postfix, "virtual_mailbox_maps = lmdb:"+lmdb+"\nvirtual_mailbox_domains = example.com\n")

	for _, tc := range []struct {
		global, web string
		mode        string
		ok          bool
	}{
		{"", "", MailboxModeMultiple, true},
		{"mailbox_mode = single\n", "tls_cert = c.pem\ntls_key = k.pem\n", MailboxModeSingle, true},
		{"mailbox_mode = multiple\n", "", MailboxModeMultiple, true},
		{"mailbox_mode = many\n", "", "", false},
		{"", "tls_cert = c.pem\n", "", false},
	} {
		write(iniPath, "postfix_config = "+postfix+"\n"+tc.global+"[web]\n"+tc.web)
		cfg, err := LoadConfig(iniPath)
		if (err == nil) != tc.ok {
			t.Errorf("%q %q: err = %v", tc.global, tc.web, err)
			continue
		}
		if tc.ok && cfg.MailboxMode != tc.mode {
			t.Errorf("%q: mode = %q", tc.global, cfg.MailboxMode)
		}
		if tc.ok && tc.web != "" && (cfg.WebTLSCert != "c.pem" || cfg.WebTLSKey != "k.pem") {
			t.Errorf("unexpected TLS files %q %q", cfg.WebTLSCert, cfg.WebTLSKey)
		}
	}

	if mode, err := LoadMailboxMode(filepath.Join(dir, "missing.ini")); err != nil || mode != MailboxModeMultiple {
		t.Errorf("missing file: %q, %v", mode, err)
	}
}

func TestMailboxEncryption(t *testing.T) {
	dir := t.TempDir()
	lmdb := filepath.Join(dir, "vmailbox")
	postfix := filepath.Join(dir, "main.cf")
	iniPath := filepath.Join(dir, "main.ini")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(lmdb+".lmdb", "")
	write(postfix, "virtual_mailbox_maps = lmdb:"+lmdb+"\nvirtual_mailbox_domains = example.com\n")

	for _, tc := range []struct {
		value string
		want  bool
		ok    bool
	}{
		{"", false, true},
		{"mailbox_encryption =\n", false, true},
		{"mailbox_encryption = allowed\n", false, true},
		{"mailbox_encryption = forbidden\n", true, true},
		{"mailbox_encryption = sometimes\n", false, false},
	} {
		write(iniPath, "postfix_config = "+postfix+"\n"+tc.value)
		cfg, err := LoadConfig(iniPath)
		if (err == nil) != tc.ok {
			t.Errorf("%q: LoadConfig err = %v", tc.value, err)
			continue
		}
		if tc.ok && cfg.EncryptionForbidden != tc.want {
			t.Errorf("%q: EncryptionForbidden = %v, want %v", tc.value, cfg.EncryptionForbidden, tc.want)
		}

		forbidden, err := LoadEncryptionForbidden(iniPath)
		if (err == nil) != tc.ok {
			t.Errorf("%q: LoadEncryptionForbidden err = %v", tc.value, err)
			continue
		}
		if tc.ok && forbidden != tc.want {
			t.Errorf("%q: forbidden = %v, want %v", tc.value, forbidden, tc.want)
		}
	}

	if forbidden, err := LoadEncryptionForbidden(filepath.Join(dir, "missing.ini")); err != nil || forbidden {
		t.Errorf("missing file: %v, %v", forbidden, err)
	}
}

func TestGetURIEscapesCredentials(t *testing.T) {
	uri := DatabaseConfig{
		Type: "mongodb", User: "ro:ot", Password: "p@ss/w%rd:?#",
		Internal: DatabaseServerConfig{Host: "::1", Port: 27017},
	}.GetURI()
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("%q: %v", uri, err)
	}
	password, _ := parsed.User.Password()
	if parsed.User.Username() != "ro:ot" || password != "p@ss/w%rd:?#" || parsed.Host != "[::1]:27017" {
		t.Errorf("credentials don't survive the round trip: %q", uri)
	}
}

// The first check of the data format runs before anything was created.
func TestLoadDataDirs(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	postfix := write("main.cf", "virtual_mailbox_base = /missing/mail\nvirtual_mailbox_maps = lmdb:/missing/mail/vmailbox\n")
	for content, want := range map[string]string{
		"postfix_config = " + postfix + "\nattachments_path = /missing/mail/attachments\n": "/missing/mail/attachments",
		"postfix_config = " + postfix + "\n":                                               "attachments",
	} {
		mail, attachments, err := LoadDataDirs(write("main.ini", content))
		if err != nil || mail != "/missing/mail" || attachments != want {
			t.Errorf("%q: %q, %q, %v", content, mail, attachments, err)
		}
	}
	for _, path := range []string{filepath.Join(dir, "none.ini"), write("broken.ini", "postfix_config = "+dir+"/none.cf\n")} {
		if _, _, err := LoadDataDirs(path); err == nil {
			t.Errorf("%s: no error", path)
		}
	}
}
