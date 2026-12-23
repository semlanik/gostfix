package wizard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gostfix/config"

	"gopkg.in/go-ini/ini.v1"
)

// RecoverOptions reads the answers from the generated files, as far as possible.
// The rest has the default values.
func RecoverOptions(dir string) Options {
	o := DefaultOptions()
	o.DataDir = dir

	cf, err := ini.LoadSources(ini.LoadOptions{SkipUnrecognizableLines: true}, filepath.Join(dir, "config", "main.cf"))
	if err == nil {
		if value := cf.Section("").Key("mydomain").String(); value != "" {
			o.Domain = value
		}
		if value := cf.Section("").Key("myhostname").String(); value != "" {
			o.Hostname = value
		}
	}

	mailboxPath := filepath.Join(dir, "config", "main.ini")
	if _, err := os.Stat(mailboxPath); err == nil {
		if mode, err := config.LoadMailboxMode(mailboxPath); err == nil && mode != "" {
			o.MailboxMode = MailboxMode(mode)
		}
	}

	composePath := filepath.Join(dir, composeFile)
	data, err := os.ReadFile(composePath)
	if err == nil {
		if doc, err := readCompose(data); err == nil {
			gostfix, ok := doc.Services[serviceGostfix]
			if ok {
				if _, ok := doc.Services[serviceMongo]; ok {
					o.Mongo.Mode = MongoContainer
				} else {
					o.Mongo.Mode = MongoExternal
				}

				for _, entry := range gostfix.Ports {
					parts := strings.Split(entry, ":")
					if len(parts) != 2 || parts[1] != "65200" {
						continue
					}
					port, err := strconv.Atoi(parts[0])
					if err == nil {
						o.WebPort = port
						break
					}
				}

				if _, ok := doc.Services[serviceCertbot]; ok {
					o.Cert.Mode = CertLetsEncrypt
					o.Cert.Staging = strings.Contains(gostfix.Environment["TLS_CERT"], "-staging/")
				} else {
					certPath := filepath.Join(dir, certFile)
					keyPath := filepath.Join(dir, keyFile)
					if fileExists(certPath) && fileExists(keyPath) {
						o.Cert = CertOptions{Mode: CertFiles, CertFile: certPath, KeyFile: keyPath}
					}
				}
			}
		}
	}

	if o.Mongo.Mode == MongoExternal {
		var settings struct {
			Databases struct {
				Gostfix struct {
					External struct {
						Host string `json:"host"`
						Port int    `json:"port"`
					} `json:"external"`
				} `json:"gostfix"`
			} `json:"databases"`
		}
		data, err := os.ReadFile(filepath.Join(dir, "config", "gostfix.json"))
		if err == nil && json.Unmarshal(data, &settings) == nil {
			external := settings.Databases.Gostfix.External
			if external.Host != "" {
				if external.Host == dockerHost {
					external.Host = "localhost"
				}
				o.Mongo.Host = external.Host
			}
			if external.Port != 0 {
				o.Mongo.Port = external.Port
			}
		}

		userFile, passwordFile := o.secretFiles()
		if value, err := readSecret(filepath.Join(dir, userFile)); err == nil {
			o.Mongo.User = value
		}
		if value, err := readSecret(filepath.Join(dir, passwordFile)); err == nil {
			o.Mongo.Password = value
		}
	}

	o.findMongoTag()
	return o
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func readSecret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSuffix(string(data), "\n")
	value = strings.TrimSuffix(value, "\r")
	return value, nil
}
