package wizard

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gostfix/config"

	"gopkg.in/go-ini/ini.v1"
)

// checkMainIni compares the values of main.ini that the container depends on
// with the rendered file want. Other differences are fine.
func checkMainIni(got, want []byte) error {
	if strings.TrimSpace(string(got)) == "" {
		return errors.New("the file is empty")
	}
	gotINI, err := ini.Load(got)
	if err != nil {
		return fmt.Errorf("parse main.ini: %w", err)
	}
	wantINI, err := ini.Load(want)
	if err != nil {
		return fmt.Errorf("parse expected main.ini: %w", err)
	}

	var errs []error
	for _, key := range []string{"web_port", "postfix_config", "service_config", "attachments_path"} {
		errs = append(errs, checkINIValue(gotINI.Section(""), wantINI.Section(""), key)...)
	}
	for _, key := range []string{"tls_cert", "tls_key"} {
		errs = append(errs, checkINIValue(gotINI.Section("web"), wantINI.Section("web"), key)...)
	}

	gotSection := gotINI.Section("")
	if gotSection.HasKey("mailbox_mode") {
		value := gotSection.Key("mailbox_mode").String()
		if value != "" && value != "single" && value != "multiple" {
			errs = append(errs, fmt.Errorf("mailbox_mode is %q, expected %q or %q", value, "single", "multiple"))
		}
	}
	// Without the key it is allowed.
	switch value := gotSection.Key("mailbox_encryption").String(); value {
	case "", config.EncryptionAllowed, config.EncryptionForbidden:
	default:
		errs = append(errs, fmt.Errorf("mailbox_encryption is %q, expected %q or %q", value, config.EncryptionAllowed, config.EncryptionForbidden))
	}
	webSection := gotINI.Section("web")
	if webSection.HasKey("session_expire_time") {
		value := webSection.Key("session_expire_time").String()
		if value != "" {
			if _, err := time.ParseDuration(value); err != nil {
				errs = append(errs, fmt.Errorf("session_expire_time is %q: %w", value, err))
			}
		}
	}

	setup := gotINI.Section("intial_setup")
	if setup.Key("enabled").MustBool(false) {
		password := setup.Key("password").String()
		if utf8.RuneCountInString(password) < 8 {
			errs = append(errs, errors.New("password must have at least 8 characters when intial_setup is enabled"))
		}
	}
	return errors.Join(errs...)
}

// checkMainCF is checkMainIni for the postfix configuration.
func checkMainCF(got, want []byte) error {
	if strings.TrimSpace(string(got)) == "" {
		return errors.New("the file is empty")
	}
	gotCF, err := config.ParsePostfix(got)
	if err != nil {
		return fmt.Errorf("parse main.cf: %w", err)
	}
	wantCF, err := config.ParsePostfix(want)
	if err != nil {
		return fmt.Errorf("parse expected main.cf: %w", err)
	}

	var errs []error
	for _, key := range []string{
		"myhostname", "mydomain", "virtual_mailbox_domains", "virtual_mailbox_base",
		"virtual_mailbox_maps", "virtual_transport", "gostfix_destination_recipient_limit",
		"smtpd_sasl_type", "smtpd_sasl_path", "smtpd_tls_cert_file", "smtpd_tls_key_file",
	} {
		if gotCF[key] != wantCF[key] {
			errs = append(errs, fmt.Errorf("%s is %q, expected %q", key, gotCF[key], wantCF[key]))
		}
	}
	return errors.Join(errs...)
}

// checkMasterCF makes sure that postfix receives mail and passes it to gostfix.
func checkMasterCF(got, want []byte) error {
	if strings.TrimSpace(string(got)) == "" {
		return errors.New("the file is empty")
	}
	gotServices, err := parseMasterCF(got)
	if err != nil {
		return fmt.Errorf("parse master.cf: %w", err)
	}
	wantServices, err := parseMasterCF(want)
	if err != nil {
		return fmt.Errorf("parse expected master.cf: %w", err)
	}

	var errs []error
	for _, name := range []string{
		"smtp inet", "submission inet", "postlog unix-dgram",
		"pickup unix", "cleanup unix", "qmgr unix", "tlsmgr unix", "rewrite unix",
		"bounce unix", "defer unix", "trace unix", "verify unix", "proxymap unix",
		"smtp unix", "error unix", "retry unix", "anvil unix", "gostfix unix", "lmtp unix",
	} {
		gotService, ok := gotServices[name]
		if !ok {
			errs = append(errs, fmt.Errorf("service %q is missing", name))
			continue
		}
		wantService := wantServices[name]
		if gotService.fields[7] != wantService.fields[7] {
			errs = append(errs, fmt.Errorf("service %q command is %q, expected %q", name, gotService.fields[7], wantService.fields[7]))
		}
		if name == "gostfix unix" && !slices.Equal(gotService.arguments, wantService.arguments) {
			errs = append(errs, fmt.Errorf("service %q arguments differ", name))
		}
	}
	return errors.Join(errs...)
}

func checkINIValue(got, want *ini.Section, key string) []error {
	if !got.HasKey(key) || got.Key(key).String() != want.Key(key).String() {
		return []error{fmt.Errorf("%s is %q, expected %q", key, got.Key(key).String(), want.Key(key).String())}
	}
	return nil
}

type masterService struct {
	fields    []string
	arguments []string
}

func parseMasterCF(data []byte) (map[string]masterService, error) {
	services := make(map[string]masterService)
	var current string
	for lineNumber, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' || line[0] == '\r' {
			if current == "" {
				return nil, fmt.Errorf("line %d: continuation without a service", lineNumber+1)
			}
			service := services[current]
			service.arguments = append(service.arguments, strings.Fields(line)...)
			services[current] = service
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			return nil, fmt.Errorf("line %d: service has fewer than 8 fields", lineNumber+1)
		}
		name := fields[0] + " " + fields[1]
		services[name] = masterService{fields: fields, arguments: append([]string(nil), fields[8:]...)}
		current = name
	}
	return services, nil
}
