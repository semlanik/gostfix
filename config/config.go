/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package config

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"gostfix/utils"

	ini "gopkg.in/ini.v1"
)

const (
	defaultConfigPath        = "data/main.ini"
	defaultServiceConfigPath = "data/gostfix.json"
)

const (
	KeyWebPort             = "web_port"
	KeyPostfixConfig       = "postfix_config"
	KeyServiceConfig       = "service_config"
	KeyAttachmentsPath     = "attachments_path"
	KeyRegistrationEnabled = "registration_enabled"
	KeyMailboxMode         = "mailbox_mode"
	KeyMailboxEncryption   = "mailbox_encryption"
)

const (
	WebSection              = "web"
	WebKeySessionExpireTime = "session_expire_time"
	WebKeyTLSCert           = "tls_cert"
	WebKeyTLSKey            = "tls_key"
)

// Values of the mailbox_mode key.
const (
	MailboxModeSingle   = "single"   // one mailbox per account
	MailboxModeMultiple = "multiple" // any number of mailboxes per account
)

// Values of the mailbox_encryption key.
const (
	EncryptionAllowed   = "allowed"   // users may encrypt their mailboxes
	EncryptionForbidden = "forbidden" // encrypted ones stay, no others are added
)

// GostfixConfig holds the runtime configuration loaded from main.ini and Postfix main.cf.
type GostfixConfig struct {
	WebPort              string
	SASLPort             string
	MyDomain             string
	VMailboxMaps         string
	VMailboxBase         string
	VMailboxDomains      []string
	ServiceConfigPath    string
	AttachmentsPath      string
	RegistrationEnabled  bool
	WebSessionExpireTime time.Duration
	MailboxMode          string
	// EncryptionForbidden keeps users from encrypting mailboxes.
	EncryptionForbidden bool
	LMTPPort            string // "" if new mail comes through mailbox files
	RecipientDelimiter  string // see StripExtension
	MessageSizeLimit    int64  // of postfix, 0: none
	WebTLSCert          string
	WebTLSKey           string
}

var (
	instanceMu sync.RWMutex
	instance   *GostfixConfig
)

// ConfigInstance returns the global GostfixConfig singleton, loading it from
// data/main.ini on first access.
func ConfigInstance() *GostfixConfig {
	instanceMu.RLock()
	cfg := instance
	instanceMu.RUnlock()
	if cfg != nil {
		return cfg
	}

	instanceMu.Lock()
	defer instanceMu.Unlock()
	if instance == nil {
		loaded, err := LoadConfig(defaultConfigPath)
		if err != nil {
			log.Fatalf("Unable to load config %s: %v", defaultConfigPath, err)
		}
		instance = loaded
	}
	return instance
}

// SetConfigInstance overrides the global GostfixConfig singleton (useful for tests or custom config paths).
func SetConfigInstance(cfg *GostfixConfig) {
	instanceMu.Lock()
	defer instanceMu.Unlock()
	instance = cfg
}

// LoadMailboxMode reads only the mailbox mode from a gostfix INI file. A missing
// file or key means MailboxModeMultiple.
func LoadMailboxMode(path string) (string, error) {
	cfg, err := ini.LooseLoad(path)
	if err != nil {
		return "", fmt.Errorf("unable to load %s: %w", path, err)
	}
	return mailboxMode(cfg)
}

// LoadEncryptionForbidden reads only whether mailbox encryption is forbidden
// from a gostfix INI file. A missing file or key means false.
func LoadEncryptionForbidden(path string) (bool, error) {
	cfg, err := ini.LooseLoad(path)
	if err != nil {
		return false, fmt.Errorf("unable to load %s: %w", path, err)
	}
	return encryptionForbidden(cfg)
}

func mailboxMode(cfg *ini.File) (string, error) {
	switch mode := cfg.Section("").Key(KeyMailboxMode).String(); mode {
	case "":
		return MailboxModeMultiple, nil
	case MailboxModeSingle, MailboxModeMultiple:
		return mode, nil
	default:
		return "", fmt.Errorf("%s must be %q or %q, got %q", KeyMailboxMode, MailboxModeSingle, MailboxModeMultiple, mode)
	}
}

func encryptionForbidden(cfg *ini.File) (bool, error) {
	switch mode := cfg.Section("").Key(KeyMailboxEncryption).String(); mode {
	case "", EncryptionAllowed:
		return false, nil
	case EncryptionForbidden:
		return true, nil
	default:
		return false, fmt.Errorf("%s must be %q or %q, got %q", KeyMailboxEncryption, EncryptionAllowed, EncryptionForbidden, mode)
	}
}

// MailboxMap returns the file of virtual_mailbox_maps. gostfix writes the new
// addresses to it, and it can only do that with lmdb.
func MailboxMap(postfix Postfix) (string, error) {
	maps := postfix[PostfixKeyVirtualMailboxMaps]
	mapType, path, _ := strings.Cut(maps, ":")
	if mapType == "hash" {
		return "", fmt.Errorf("%s is %q, but gostfix can't add new addresses to hash: maps, and postfix would refuse their mail. Use lmdb:<path>, and see \"Delivery\" in README.md for %s", PostfixKeyVirtualMailboxMaps, maps, PostfixKeyVirtualTransport)
	}
	if mapType != "lmdb" || path == "" {
		return "", fmt.Errorf("%s is not set properly: expected lmdb:<path>, got %q", PostfixKeyVirtualMailboxMaps, maps)
	}
	if !strings.HasSuffix(path, ".lmdb") {
		path += ".lmdb"
	}
	return path, nil
}

// LoadDataDirs returns the directories of mail and attachments. Unlike LoadConfig
// it accepts that they, or the mailbox map in them, don't exist yet.
func LoadDataDirs(path string) (mail, attachments string, err error) {
	cfg, err := ini.Load(path)
	if err != nil {
		return "", "", fmt.Errorf("unable to load %s: %w", path, err)
	}
	postfixConfigPath := cfg.Section("").Key(KeyPostfixConfig).String()
	postfix, err := LoadPostfix(postfixConfigPath)
	if err != nil {
		return "", "", err
	}
	return postfix[PostfixKeyVirtualMailboxBase], attachmentsPath(cfg), nil
}

func attachmentsPath(cfg *ini.File) string {
	if path := cfg.Section("").Key(KeyAttachmentsPath).String(); path != "" {
		return path
	}
	return "attachments"
}

// LoadConfig parses a gostfix INI configuration file and the referenced Postfix main.cf.
func LoadConfig(path string) (*GostfixConfig, error) {
	cfg, err := ini.Load(path)
	if err != nil {
		return nil, fmt.Errorf("unable to load %s: %w", path, err)
	}

	webPort := cfg.Section("").Key(KeyWebPort).String()
	if webPort == "" {
		log.Printf("Web server port is not specified in configuration file, use default 65200")
		webPort = "65200"
	}

	postfixConfigPath := cfg.Section("").Key(KeyPostfixConfig).String()
	if !utils.FileExists(postfixConfigPath) {
		return nil, fmt.Errorf("unable to find postfix config %s", postfixConfigPath)
	}

	postfix, err := LoadPostfix(postfixConfigPath)
	if err != nil {
		return nil, err
	}

	resolvedMapPath, err := MailboxMap(postfix)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", postfixConfigPath, err)
	}

	if !utils.FileExists(resolvedMapPath) {
		return nil, fmt.Errorf("virtual mailbox map %s does not exist, check %s in %s", resolvedMapPath, PostfixKeyVirtualMailboxMaps, postfixConfigPath)
	}

	if !SendersChecked(postfix) {
		log.Printf("Warning: %s in %s doesn't have %s. Unless master.cf has it, postfix refuses mail of all users or lets them send with any address",
			PostfixKeySenderLoginMaps, postfixConfigPath, postfix[PostfixKeyVirtualMailboxMaps])
	}

	baseDir := postfix[PostfixKeyVirtualMailboxBase]
	if baseDir != "" {
		if !utils.DirectoryExists(baseDir) {
			return nil, fmt.Errorf("base dir %s does not exist, check %s in %s", baseDir, PostfixKeyVirtualMailboxBase, postfixConfigPath)
		}
	}

	domains := postfix[PostfixKeyVirtualMailboxDomains]
	var validDomains []string
	for _, domain := range strings.Fields(domains) {
		if utils.RegExpUtilsInstance().DomainChecker.MatchString(domain) {
			validDomains = append(validDomains, domain)
		}
	}

	if len(validDomains) == 0 {
		return nil, fmt.Errorf("virtual mailbox domains %q are not configured properly, check %s in %s", domains, PostfixKeyVirtualMailboxDomains, postfixConfigPath)
	}

	myDomain := postfix[PostfixKeyMyDomain]
	if myDomain == "" {
		myDomain = "localhost"
	}

	registrationEnabled := cfg.Section("").Key(KeyRegistrationEnabled).String()

	loginPort := saslPort(postfix)
	if old := cfg.Section("").Key("sasl_port").String(); old != "" && old != loginPort {
		log.Printf("sasl_port = %s in %s is not used any more, the port is %s: it comes from %s in %s", old, path, loginPort, PostfixKeySASLPath, postfixConfigPath)
	}

	webSessionExpireTime, err := time.ParseDuration(cfg.Section(WebSection).Key(WebKeySessionExpireTime).String())
	if err != nil {
		webSessionExpireTime = 24 * time.Hour
		log.Printf("Unable to read web session expire time. 24h by default.")
	}

	mode, err := mailboxMode(cfg)
	if err != nil {
		return nil, err
	}
	encryptionForbidden, err := encryptionForbidden(cfg)
	if err != nil {
		return nil, err
	}
	deliveryPort, err := lmtpPort(postfix)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", postfixConfigPath, err)
	}

	sizeLimit, err := MessageSizeLimit(postfix)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", postfixConfigPath, err)
	}

	tlsCert := cfg.Section(WebSection).Key(WebKeyTLSCert).String()
	tlsKey := cfg.Section(WebSection).Key(WebKeyTLSKey).String()
	if (tlsCert == "") != (tlsKey == "") {
		return nil, fmt.Errorf("%s and %s must be set together", WebKeyTLSCert, WebKeyTLSKey)
	}

	return &GostfixConfig{
		WebPort:              webPort,
		SASLPort:             loginPort,
		MyDomain:             myDomain,
		VMailboxBase:         baseDir,
		VMailboxMaps:         resolvedMapPath,
		VMailboxDomains:      validDomains,
		ServiceConfigPath:    serviceConfigPath(cfg),
		AttachmentsPath:      attachmentsPath(cfg),
		RegistrationEnabled:  registrationEnabled == "true",
		WebSessionExpireTime: webSessionExpireTime,
		MailboxMode:          mode,
		EncryptionForbidden:  encryptionForbidden,
		LMTPPort:             deliveryPort,
		RecipientDelimiter:   RecipientDelimiter(postfix),
		MessageSizeLimit:     sizeLimit,
		WebTLSCert:           tlsCert,
		WebTLSKey:            tlsKey,
	}, nil
}
