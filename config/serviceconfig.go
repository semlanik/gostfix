/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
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
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
)

type ServiceConfig struct {
	UseExternalConfig bool                                  `json:"useExternal"`
	Databases         map[string]DatabaseConfig             `json:"databases"`
	Services          map[string]map[string]InterfaceConfig `json:"services"`
}

type DatabaseConfig struct {
	UseExternalConfig bool
	Type              string               `json:"type"`
	User              string               `json:"user"`
	Password          string               `json:"password"`
	Internal          DatabaseServerConfig `json:"internal"`
	External          DatabaseServerConfig `json:"external"`
}

type InterfaceConfig struct {
	Internal InterfaceServerConfig `json:"internal"`
	External InterfaceServerConfig `json:"external"`
}

type DatabaseServerConfig struct {
	Host string `json:"host"`
	Port uint16 `json:"port"`
}

type InterfaceServerConfig struct {
	Host                 string `json:"host"`
	Port                 uint16 `json:"port"`
	ProxyHost            string `json:"proxyHost"`
	ProxyPort            uint16 `json:"proxyPort"`
	SkipTokenInterceptor bool   `json:"skipTokenInterceptor"`
	Insecure             bool   `json:"insecure"`
	CertFile             string `json:"cert"`
	KeyFile              string `json:"key"`
}

// NewServiceConfig loads a ServiceConfig from disk using os.Args, panicking on error.
func NewServiceConfig(configPath string) *ServiceConfig {
	sc, err := LoadServiceConfig(configPath, os.Args)
	if err != nil {
		panic(err)
	}
	return sc
}

// LoadServiceConfig loads and decodes a JSON service configuration file, applying CLI overrides
// (-useExternal, -secrets <dir>) from args.
func LoadServiceConfig(configPath string, args []string) (*ServiceConfig, error) {
	configFile, err := os.Open(configPath)
	if err != nil {
		return nil, fmt.Errorf("unable to open config file %s: %w", configPath, err)
	}
	defer configFile.Close()

	data, err := io.ReadAll(configFile)
	if err != nil {
		return nil, fmt.Errorf("unable to read config file %s: %w", configPath, err)
	}

	sc := &ServiceConfig{}
	if err := json.Unmarshal(data, sc); err != nil {
		return nil, fmt.Errorf("unable to decode config file %s: %w", configPath, err)
	}

	secretsDir := "/run/secrets"
	for idx := 0; idx < len(args); idx++ {
		switch args[idx] {
		case "-useExternal":
			sc.UseExternalConfig = true
		case "-secrets":
			if idx+1 < len(args) {
				secretsDir = args[idx+1]
				idx++
			}
		}
	}

	for idx, db := range sc.Databases {
		db.UseExternalConfig = sc.UseExternalConfig
		db.readCredentials(secretsDir)
		sc.Databases[idx] = db
	}
	return sc, nil
}

func (dbc *DatabaseConfig) readCredentials(secretsDir string) {
	tryReadFromFile(&dbc.User, filepath.Join(secretsDir, "dbuser"))
	tryReadFromFile(&dbc.Password, filepath.Join(secretsDir, "dbpassword"))
}

func tryReadFromFile(value *string, defaultFile string) {
	if value == nil {
		return
	}

	fileToRead := defaultFile
	if *value != "" {
		fileToRead = *value
	}

	f, err := os.Open(fileToRead)
	if err != nil {
		return
	}
	defer f.Close()

	s := bufio.NewScanner(f)
	if s.Scan() {
		*value = s.Text()
	}
}

// GetURI returns the database type specific URI to connect to the database client interface.
func (dbc DatabaseConfig) GetURI() string {
	serverCfg := dbc.Internal
	if dbc.UseExternalConfig {
		serverCfg = dbc.External
	}

	uri := url.URL{
		Scheme: dbc.Type,
		Host:   net.JoinHostPort(serverCfg.Host, strconv.Itoa(int(serverCfg.Port))),
	}
	if dbc.User != "" {
		if dbc.Password != "" {
			uri.User = url.UserPassword(dbc.User, dbc.Password)
		} else {
			uri.User = url.User(dbc.User)
		}
	}
	return uri.String()
}
