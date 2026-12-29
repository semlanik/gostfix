package wizard

import (
	"strings"
	"testing"
)

func checkiniRender(t *testing.T) (mainINI, mainCF, masterCF []byte) {
	t.Helper()
	o := testOptions(t)
	var err error
	mainINI, err = RenderMainIni(o)
	if err != nil {
		t.Fatal(err)
	}
	mainCF, err = RenderPostfixMain(o)
	if err != nil {
		t.Fatal(err)
	}
	masterCF, err = RenderPostfixMaster(o)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func checkiniReplaceKey(t *testing.T, want []byte, key, replacement string) []byte {
	t.Helper()
	for _, line := range strings.Split(string(want), "\n") {
		if strings.HasPrefix(line, key+" = ") {
			return []byte(strings.ReplaceAll(string(want), line, replacement))
		}
	}
	t.Fatalf("rendered file has no %s key", key)
	return nil
}

func checkiniRemoveKey(t *testing.T, want []byte, key string) []byte {
	t.Helper()
	for _, line := range strings.Split(string(want), "\n") {
		if strings.HasPrefix(line, key+" = ") {
			return []byte(strings.ReplaceAll(string(want), line, "# "+line))
		}
	}
	t.Fatalf("rendered file has no %s key", key)
	return nil
}

func checkiniServiceLine(want []byte, service string) string {
	for _, line := range strings.Split(string(want), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0]+" "+fields[1] == service {
			return line
		}
	}
	return ""
}

func TestCheckMainIni(t *testing.T) {
	want, _, _ := checkiniRender(t)
	keys := []string{"web_port", "postfix_config", "service_config", "attachments_path", "tls_cert", "tls_key"}
	for _, key := range keys {
		for _, remove := range []bool{false, true} {
			name := "replace"
			if remove {
				name = "remove"
			}
			t.Run(key+"/"+name, func(t *testing.T) {
				got := want
				if remove {
					got = checkiniRemoveKey(t, want, key)
				} else {
					got = checkiniReplaceKey(t, want, key, key+" = broken")
				}
				err := checkMainIni(got, want)
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("error = %v, want it to name %s", err, key)
				}
			})
		}
	}
	t.Run("broken line", func(t *testing.T) {
		got := append(append([]byte(nil), want...), []byte("\nBROKEN\n")...)
		if err := checkMainIni(got, want); err == nil {
			t.Fatal("expected a parse error")
		}
	})
	t.Run("accepted changes", func(t *testing.T) {
		got := checkiniReplaceKey(t, want, "registration_enabled", "registration_enabled = changed")
		got = checkiniReplaceKey(t, got, "mailbox_mode", "mailbox_mode = multiple")
		got = append(got, []byte("\n# an accepted comment\n")...)
		if err := checkMainIni(got, want); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCheckMainIniValues(t *testing.T) {
	want, _, _ := checkiniRender(t)
	for _, tt := range []struct {
		name, key, line, wrong string // wrong is the key in the error, "" if the value is fine
	}{
		{"unknown mailbox mode", "mailbox_mode", "mailbox_mode = some", "mailbox_mode"},
		{"no mailbox mode", "mailbox_mode", "", ""},
		{"forbidden encryption", "mailbox_encryption", "mailbox_encryption = forbidden", ""},
		{"no encryption key", "mailbox_encryption", "", ""},
		{"unknown encryption value", "mailbox_encryption", "mailbox_encryption = no", "mailbox_encryption"},
		{"broken duration", "session_expire_time", "session_expire_time = soon", "session_expire_time"},
		{"other duration", "session_expire_time", "session_expire_time = 1h30m", ""},
		// Nothing reads this section any more.
		{"setup without password", "tls_key", "tls_key = /run/gostfix/tls/key.pem\n[intial_setup]\nenabled = true\npassword = short", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := checkMainIni(checkiniReplaceKey(t, want, tt.key, tt.line), want)
			if tt.wrong == "" && err != nil || tt.wrong != "" && (err == nil || !strings.Contains(err.Error(), tt.wrong)) {
				t.Errorf("error = %v", err)
			}
		})
	}
	for _, empty := range []string{"", " \n\t\n"} {
		if checkMainIni([]byte(empty), want) == nil || checkMainCF([]byte(empty), want) == nil || checkMasterCF([]byte(empty), want) == nil {
			t.Errorf("%q was accepted", empty)
		}
	}
}

func TestCheckMainCF(t *testing.T) {
	_, want, _ := checkiniRender(t)
	keys := []string{"myhostname", "mydomain", "virtual_mailbox_domains", "virtual_mailbox_base", "virtual_mailbox_maps", "virtual_transport", "gostfix_destination_recipient_limit", "smtpd_sasl_type", "smtpd_sasl_path", "smtpd_tls_cert_file", "smtpd_tls_key_file"}
	for _, key := range keys {
		for _, remove := range []bool{false, true} {
			name := "replace"
			if remove {
				name = "remove"
			}
			t.Run(key+"/"+name, func(t *testing.T) {
				got := want
				if remove {
					got = checkiniRemoveKey(t, want, key)
				} else {
					got = checkiniReplaceKey(t, want, key, key+" = broken")
				}
				err := checkMainCF(got, want)
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("error = %v, want it to name %s", err, key)
				}
			})
		}
	}
	t.Run("broken line", func(t *testing.T) {
		got := append(append([]byte(nil), want...), []byte("\nBROKEN\n")...)
		if err := checkMainCF(got, want); err == nil {
			t.Fatal("expected a parse error")
		}
	})
	// Without the map, the submission service of master.cf refuses every sender.
	t.Run("logins of the senders", func(t *testing.T) {
		const key = "smtpd_sender_login_maps"
		for _, got := range [][]byte{checkiniRemoveKey(t, want, key), checkiniReplaceKey(t, want, key, key+" ="), checkiniReplaceKey(t, want, key, key+" = lmdb:/other")} {
			if err := checkMainCF(got, want); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("error = %v, want it to name %s", err, key)
			}
		}
		if err := checkMainCF(checkiniReplaceKey(t, want, key, key+" = lmdb:/other, lmdb:/postfix/vmailbox"), want); err != nil {
			t.Errorf("another map besides: %v", err)
		}
	})
	t.Run("accepted changes", func(t *testing.T) {
		got := checkiniReplaceKey(t, want, "message_size_limit", "message_size_limit = changed")
		got = append(got, []byte("\n# an accepted comment\n")...)
		if err := checkMainCF(got, want); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCheckMasterCF(t *testing.T) {
	_, _, want := checkiniRender(t)
	services := []string{"smtp inet", "submission inet", "postlog unix-dgram"}
	for _, name := range []string{"pickup", "cleanup", "qmgr", "tlsmgr", "rewrite", "bounce", "defer", "trace", "verify", "proxymap", "smtp", "error", "retry", "anvil", "gostfix", "lmtp"} {
		services = append(services, name+" unix")
	}
	for _, service := range services {
		line := checkiniServiceLine(want, service)
		if line == "" {
			t.Fatalf("rendered master.cf has no %s service", service)
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			t.Fatalf("rendered %s service has fewer than 8 fields", service)
		}
		t.Run(service+"/missing", func(t *testing.T) {
			fields := strings.Fields(line)
			fields[0] = "broken"
			got := []byte(strings.ReplaceAll(string(want), line, strings.Join(fields, " ")))
			err := checkMasterCF(got, want)
			if err == nil || !strings.Contains(err.Error(), `service "`+service+`"`) {
				t.Fatalf("error = %v, want it to name %s", err, service)
			}
		})
		t.Run(service+"/command", func(t *testing.T) {
			fields := strings.Fields(line)
			fields[7] = "broken"
			got := []byte(strings.ReplaceAll(string(want), line, strings.Join(fields, " ")))
			err := checkMasterCF(got, want)
			if err == nil || !strings.Contains(err.Error(), `service "`+service+`"`) {
				t.Fatalf("error = %v, want it to name %s", err, service)
			}
		})
	}
	t.Run("accepted changes", func(t *testing.T) {
		got := strings.Replace(string(want), checkiniServiceLine(want, "smtp inet"), "smtp inet n - n - 50 smtpd -v", 1)
		got += "smtps inet n - n - - smtpd\n  -o smtpd_tls_wrappermode=yes\n"
		if err := checkMasterCF([]byte(got), want); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	t.Run("gostfix arguments", func(t *testing.T) {
		got := []byte(strings.ReplaceAll(string(want), "${recipient}", "${broken}"))
		err := checkMasterCF(got, want)
		if err == nil || !strings.Contains(err.Error(), `service "gostfix unix"`) {
			t.Fatalf("error = %v, want it to name gostfix unix", err)
		}
	})
}
