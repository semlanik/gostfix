/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package config

import (
	"fmt"

	"gostfix/utils"

	ini "gopkg.in/go-ini/ini.v1"
)

// Manage is what gostfixmanage needs to change users like the server does.
type Manage struct {
	MailboxMode   string
	ServiceConfig string
	MailDir       string // "" if it isn't known
	Attachments   string
	MailboxMap    string // "" if there is none that can be changed
}

// LoadManage accepts more than LoadConfig: without main.ini everything has its
// default, and the directories and the map may not exist yet.
func LoadManage(path string) (Manage, error) {
	cfg, err := ini.LooseLoad(path)
	if err != nil {
		return Manage{}, fmt.Errorf("unable to load %s: %w", path, err)
	}
	mode, err := mailboxMode(cfg)
	if err != nil {
		return Manage{}, err
	}
	m := Manage{MailboxMode: mode, ServiceConfig: serviceConfigPath(cfg), Attachments: attachmentsPath(cfg)}

	postfixPath := cfg.Section("").Key(KeyPostfixConfig).String()
	if postfixPath == "" {
		return m, nil
	}
	postfix, err := LoadPostfix(postfixPath)
	if err != nil {
		return Manage{}, err
	}
	m.MailDir = postfix[PostfixKeyVirtualMailboxBase]
	if file, err := MailboxMap(postfix); err == nil && utils.FileExists(file) {
		m.MailboxMap = file
	}
	return m, nil
}

func serviceConfigPath(cfg *ini.File) string {
	if path := cfg.Section("").Key(KeyServiceConfig).String(); path != "" {
		return path
	}
	return defaultServiceConfigPath
}
