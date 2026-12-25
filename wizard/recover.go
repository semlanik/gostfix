package wizard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"gostfix/config"
)

// RecoverOptions reads the answers from the generated files, as far as possible.
// The rest has the default values.
func RecoverOptions(dir string) Options {
	o := DefaultOptions()
	o.DataDir = dir

	cf, err := config.LoadPostfix(filepath.Join(dir, "config", "main.cf"))
	if err == nil {
		if value := cf["mydomain"]; value != "" {
			o.Domain = value
		}
		if value := cf["myhostname"]; value != "" {
			o.Hostname = value
		}
	}
	o.findDelivery()

	mailboxPath := filepath.Join(dir, "config", "main.ini")
	if _, err := os.Stat(mailboxPath); err == nil {
		if mode, err := config.LoadMailboxMode(mailboxPath); err == nil && mode != "" {
			o.MailboxMode = MailboxMode(mode)
		}
		if forbidden, err := config.LoadEncryptionForbidden(mailboxPath); err == nil {
			o.ForbidEncryption = forbidden
		}
	}

	userFile, passwordFile := "", ""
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

				o.findPorts(gostfix)
				o.findCertificate(doc)
				userFile, passwordFile = credentials(doc, userFile, passwordFile)
			}
		}
	}

	if o.Mongo.Mode == MongoExternal {
		type address struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		var settings struct {
			UseExternal bool `json:"useExternal"`
			Databases   struct {
				Gostfix struct{ Internal, External address } `json:"gostfix"`
			} `json:"databases"`
		}
		data, err := os.ReadFile(filepath.Join(dir, "config", "gostfix.json"))
		if err == nil && json.Unmarshal(data, &settings) == nil {
			found := settings.Databases.Gostfix.Internal
			if settings.UseExternal {
				found = settings.Databases.Gostfix.External
			}
			if found.Host != "" {
				if found.Host == dockerHost {
					found.Host = "localhost"
				}
				o.Mongo.Host = found.Host
			}
			if found.Port != 0 {
				o.Mongo.Port = found.Port
			}
		}

		if ownUser, ownPassword := o.secretFiles(); userFile == "" {
			userFile, passwordFile = ownUser, ownPassword
		}
		if value, err := readSecret(within(dir, userFile)); err == nil {
			o.Mongo.User = value
		}
		if value, err := readSecret(within(dir, passwordFile)); err == nil {
			o.Mongo.Password = value
		}
	}

	o.findMongoTag()
	return o
}

func within(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// credentials returns the files of a hand-written installation.
func credentials(doc composeDoc, user, password string) (string, string) {
	u, p := doc.Secrets["dbuser"].File, doc.Secrets["dbpassword"].File
	if u == "" || p == "" {
		return user, password
	}
	return u, p
}

// findPorts takes the first address of each port.
func (o *Options) findPorts(gostfix serviceDoc) {
	mail, submission, web := false, false, false
	for _, entry := range gostfix.Ports {
		p, ok := published(entry)
		if !ok {
			continue
		}
		switch portContainer(entry) {
		case "25":
			if !mail {
				o.MailAddress, mail = p.Address, true
			}
		case "587":
			submission = true
		case "65200":
			if !web {
				o.WebAddress, o.WebPort, web = p.Address, p.Port, true
			}
		}
	}
	o.NoSubmission = mail && !submission
}

// findCertificate tells where the certificate comes from.
func (o *Options) findCertificate(doc composeDoc) {
	const dir = "/etc/letsencrypt" // in the container and on the machine
	gostfix := doc.Services[serviceGostfix]
	paths := []string{gostfix.Environment["TLS_CERT"], gostfix.Environment["TLS_KEY"]}
	for _, volume := range gostfix.Volumes {
		paths = append(paths, volume.Source)
	}
	name := ""
	for _, path := range paths {
		rest, ok := strings.CutPrefix(path, dir+"/live/")
		if first, _, _ := strings.Cut(rest, "/"); ok && name == "" && certificateName.MatchString(first) {
			name = first
		}
	}
	cert, key := filepath.Join(o.DataDir, certFile), filepath.Join(o.DataDir, keyFile)
	if _, ok := doc.Services[serviceCertbot]; ok {
		// Of an older wizard. The certbot of this machine doesn't know the certificate.
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Staging: strings.HasSuffix(name, "-staging")}
	} else if name != "" {
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Name: name}
	} else if hook, err := HookOf(o.DataDir); err == nil && hook != "" {
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Name: hook}
	} else if fileExists(cert) && fileExists(key) {
		o.Cert = CertOptions{Mode: CertFiles, CertFile: cert, KeyFile: key}
	}
	if o.Cert.Name != "" {
		data, _ := os.ReadFile(filepath.Join(LetsEncryptDir, "live", o.Cert.Name, "fullchain.pem"))
		o.Cert.Staging = isStaging(data)
	}
}

// findDelivery reads the way of delivery from main.cf. Without the file it's the
// one of new installations: they lose nothing of what is left in mailbox files.
func (o *Options) findDelivery() {
	cf, err := config.LoadPostfix(filepath.Join(o.DataDir, "config", "main.cf"))
	if err != nil {
		return
	}
	o.Delivery = DeliveryFile
	if config.UsesLMTP(cf) {
		o.Delivery = DeliveryLMTP
	}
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
