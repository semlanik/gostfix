package wizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"charm.land/huh/v2"
)

// allAddresses is the answer for an empty address: an empty answer keeps the
// present value.
const allAddresses = "all"

// webAnswers are the answers about addresses and ports.
type webAnswers struct {
	behind                    bool // a web server
	port, address, serverPort string
	mail                      string
	submission                bool
}

func newWebAnswers(o Options) *webAnswers {
	a := &webAnswers{
		behind: o.WebAddress != "", port: "443", address: "127.0.0.1", serverPort: "65200",
		mail: allAddresses, submission: !o.NoSubmission,
	}
	if a.behind {
		a.address, a.serverPort = o.WebAddress, strconv.Itoa(o.WebPort)
	} else {
		a.port = strconv.Itoa(o.WebPort)
		// The one that answers for an existing installation may be gostfix.
		a.behind = o.Installed == nil && !o.Fresh && !o.TakeOver && PortAnswers(443)
	}
	if o.MailAddress != "" {
		a.mail = o.MailAddress
	}
	return a
}

func validWebPort(s string) error {
	port, err := ParsePort(s)
	if err == nil && (port == 25 || port == 587) {
		err = errors.New("ports 25 and 587 are used by the mail server")
	}
	return err
}

func (a *webAnswers) accessSection(fio FormIO) section {
	return section{
		title: "Web interface",
		fields: []huh.Field{
			choice(fio, "How do users reach the web interface?", &a.behind,
				huh.NewOption("Directly, gostfix is open on a port of this machine", false),
				huh.NewOption("Through a web server of this machine, for example nginx", true),
			),
		},
	}
}

func (a *webAnswers) directSection(fio FormIO) section {
	return section{
		title:  "Direct access",
		hidden: func() bool { return a.behind },
		fields: []huh.Field{fio.input("HTTPS port of the web interface", "", &a.port, validWebPort)},
	}
}

func (a *webAnswers) serverSection(fio FormIO) section {
	return section{
		title:       "Access for the web server",
		description: "gostfix is only open here, with HTTPS. The wizard shows a configuration for nginx at the end.",
		hidden:      func() bool { return !a.behind },
		fields: []huh.Field{
			fio.input("Address", "an IP of this machine", &a.address, ValidateAddress),
			fio.input("Port", "", &a.serverPort, validWebPort),
		},
	}
}

func (a *webAnswers) apply(o *Options) {
	o.WebAddress, o.MailAddress, o.NoSubmission = "", "", !a.submission
	port := a.port
	if a.behind {
		o.WebAddress, port = a.address, a.serverPort
	}
	o.WebPort, _ = ParsePort(port)
	if a.mail != allAddresses {
		o.MailAddress = a.mail
	}
}

// certbotAnswers are the answers for a new certificate. They aren't needed if
// certbot has one already.
type certbotAnswers struct {
	o        *Options
	hostname func() string
	webroot  bool
	dir      string

	looked  string // for which answers the certificate was looked up
	found   string
	present string // name before the questions
}

func newCertbotAnswers(o *Options, hostname func() string) *certbotAnswers {
	a := &certbotAnswers{o: o, hostname: hostname, webroot: o.Cert.Webroot != "", dir: o.Cert.Webroot, present: o.Cert.Name}
	// The certbot container of older versions has port 80 itself.
	if !a.webroot && !exists(filepath.Join(o.DataDir, "letsencrypt")) {
		a.webroot = PortAnswers(80)
	}
	if a.dir == "" {
		a.dir = "/var/www/html"
	}
	return a
}

// certificate looks again after other answers. The form asks very often.
func (a *certbotAnswers) certificate() string {
	key := fmt.Sprint(a.hostname(), a.o.Cert.Staging)
	if a.looked != key {
		o := *a.o
		o.Hostname, o.Cert.Name = a.hostname(), a.present
		a.found, _ = FindCertificate(o, time.Now()) // an error comes again before anything is changed
		a.looked = key
	}
	return a.found
}

func (a *certbotAnswers) unneeded() bool {
	return a.o.Cert.Mode != CertLetsEncrypt || a.certificate() != ""
}

func (a *certbotAnswers) accountSection(fio FormIO) section {
	return section{
		title:       "New certificate",
		description: "Terms of service: https://letsencrypt.org/repository/",
		hidden:      a.unneeded,
		fields: []huh.Field{
			fio.input("Contact e-mail", "for problems with the certificate", &a.o.Cert.Email, ValidateEmail),
			huh.NewConfirm().Title("Do you agree to the terms of service?").Value(&a.o.Cert.AgreeTOS).Validate(check(fio, func(agree bool) error {
				if !agree {
					return errors.New("Let's Encrypt requires the agreement, go back to choose another certificate")
				}
				return nil
			})),
		},
	}
}

func (a *certbotAnswers) proofSection(fio FormIO) section {
	return section{
		title:       "Proof of the host name",
		description: "Let's Encrypt opens http://<host name>/, now and for every renewal.",
		hidden:      a.unneeded,
		fields: []huh.Field{
			choice(fio, "Who answers on port 80?", &a.webroot,
				huh.NewOption("certbot itself, nothing else uses the port", false),
				huh.NewOption("The web server of this machine, certbot writes to its directory", true),
			),
		},
	}
}

func (a *certbotAnswers) directorySection(fio FormIO) section {
	return section{
		title:  "Directory of the web server",
		hidden: func() bool { return a.unneeded() || !a.webroot },
		fields: []huh.Field{
			fio.input("Directory with the files for this host name", "", &a.dir, func(s string) error {
				if !filepath.IsAbs(s) {
					return errors.New("the path has to be absolute")
				}
				info, err := os.Stat(s)
				if err == nil && !info.IsDir() {
					err = fmt.Errorf("%s is not a directory", s)
				}
				return err
			}),
		},
	}
}

func (a *certbotAnswers) apply() {
	if a.o.Cert.Mode != CertLetsEncrypt {
		a.o.Cert.Name, a.o.Cert.Webroot = "", ""
		return
	}
	a.o.Cert.Name = a.certificate()
	if a.o.Cert.Name == "" {
		a.o.Cert.Webroot = ""
		if a.webroot {
			a.o.Cert.Webroot = a.dir
		}
	}
}
