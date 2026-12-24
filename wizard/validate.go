package wizard

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"gostfix/utils"
)

var mongoLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func ValidateDomain(s string) error {
	if !utils.RegExpUtilsInstance().DomainChecker.MatchString(s) {
		return fmt.Errorf("%q is not a domain name in lower case, like example.com", s)
	}
	return nil
}

func ValidateMongoHost(s string) error {
	if s == "" {
		return errors.New("MongoDB host is empty")
	}
	if net.ParseIP(s) != nil {
		return nil
	}
	for _, label := range strings.Split(s, ".") {
		if !mongoLabel.MatchString(label) {
			return fmt.Errorf("invalid MongoDB host %q", s)
		}
	}
	return nil
}

// certificateName is a file name that is safe in paths and shell scripts.
var certificateName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// ValidateAddress accepts an IP of this machine. All addresses are the empty text.
func ValidateAddress(s string) error {
	if ip := net.ParseIP(s); ip == nil || ip.IsUnspecified() {
		return fmt.Errorf("%q is not an IP address of this machine, like 127.0.0.1", s)
	}
	return nil
}

func ValidateFullName(s string) error {
	if s == "" {
		return nil
	}
	if len(s) > 127 {
		return errors.New("full name exceeds 127 bytes")
	}
	if !utils.RegExpUtilsInstance().FullNameChecker.MatchString(s) {
		return fmt.Errorf("invalid full name %q", s)
	}
	return nil
}

func ValidatePassword(s string) error {
	if len(s) < 8 || len(s) > 72 {
		return errors.New("password must be 8 to 72 bytes")
	}
	return ValidateSecretLine(s)
}

func ValidateSecretLine(s string) error {
	for _, r := range s {
		if unicode.IsControl(r) {
			return errors.New("secret must not contain control characters")
		}
	}
	return nil
}

func ValidateEmail(email string) error {
	if !utils.RegExpUtilsInstance().EmailChecker.MatchString(email) ||
		strings.ContainsAny(email, `/"`) {
		return fmt.Errorf("invalid email address %q", email)
	}
	return nil
}

func ValidateEmailIn(email, domain string) error {
	if err := ValidateEmail(email); err != nil {
		return err
	}
	if email[strings.LastIndex(email, "@")+1:] != domain {
		return fmt.Errorf("email %q is not in domain %q", email, domain)
	}
	return nil
}

func ParseEmailList(s string) []string {
	var result []string
	seen := make(map[string]bool)
	for _, email := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if !seen[email] {
			seen[email] = true
			result = append(result, email)
		}
	}
	return result
}

func ParsePort(s string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q", s)
	}
	return port, nil
}

func (o Options) Validate() error {
	var errs []error
	if !filepath.IsAbs(o.DataDir) || o.DataDir == "/" {
		errs = append(errs, errors.New("data directory must be absolute and not /"))
	}
	if o.SourceDir == "" {
		errs = append(errs, errors.New("source directory is empty"))
	}
	if err := ValidateDomain(o.Domain); err != nil {
		errs = append(errs, err)
	}
	if err := ValidateDomain(o.Hostname); err != nil {
		errs = append(errs, err)
	}
	switch {
	case o.WebPort < 1 || o.WebPort > 65535:
		errs = append(errs, fmt.Errorf("invalid web port %d", o.WebPort))
	case o.WebPort == 25 || o.WebPort == 587:
		errs = append(errs, fmt.Errorf("web port %d is used by the mail server", o.WebPort))
	case o.WebPort == 80 && o.Cert.Mode == CertLetsEncrypt && o.Cert.Webroot == "":
		errs = append(errs, errors.New("web port 80 is needed by Let's Encrypt"))
	}
	for _, address := range []string{o.WebAddress, o.MailAddress} {
		if err := emptyOr(ValidateAddress)(address); err != nil {
			errs = append(errs, err)
		}
	}
	if o.Mongo.Mode != MongoContainer && o.Mongo.Mode != MongoExternal {
		errs = append(errs, fmt.Errorf("invalid MongoDB mode %q", o.Mongo.Mode))
	}
	if o.Mongo.Mode == MongoExternal {
		if err := ValidateMongoHost(o.Mongo.Host); err != nil {
			errs = append(errs, err)
		}
		if o.Mongo.Port < 1 || o.Mongo.Port > 65535 {
			errs = append(errs, fmt.Errorf("invalid MongoDB port %d", o.Mongo.Port))
		}
		for _, s := range []string{o.Mongo.User, o.Mongo.Password} {
			if err := ValidateSecretLine(s); err != nil {
				errs = append(errs, fmt.Errorf("MongoDB credentials: %w", err))
			}
		}
		if o.Mongo.User == "" && o.Mongo.Password != "" {
			errs = append(errs, errors.New("MongoDB password without user"))
		}
	} else if err := ValidateSecretLine(o.Mongo.Password); err != nil {
		errs = append(errs, err)
	}
	if o.MailboxMode != MailboxSingle && o.MailboxMode != MailboxMultiple {
		errs = append(errs, fmt.Errorf("invalid mailbox mode %q", o.MailboxMode))
	}
	if o.Delivery != DeliveryLMTP && o.Delivery != DeliveryFile {
		errs = append(errs, fmt.Errorf("invalid mail delivery %q", o.Delivery))
	}
	if err := ValidateEmailIn(o.User.Email, o.Domain); err != nil {
		errs = append(errs, err)
	}
	if err := ValidateFullName(o.User.FullName); err != nil {
		errs = append(errs, err)
	}
	if o.needsUser() {
		if err := ValidatePassword(o.User.Password); err != nil {
			errs = append(errs, err)
		}
	}
	for _, email := range o.User.ExtraEmails {
		if err := ValidateEmailIn(email, o.Domain); err != nil {
			errs = append(errs, err)
		}
		if email == o.User.Email {
			errs = append(errs, errors.New("extra email duplicates the user email"))
		}
	}
	if len(o.User.ExtraEmails) > 0 && o.MailboxMode != MailboxMultiple {
		errs = append(errs, errors.New("extra emails require multiple mailboxes"))
	}
	if o.Cert.Mode != CertLetsEncrypt && o.Cert.Mode != CertFiles && o.Cert.Mode != CertSelfSigned {
		errs = append(errs, fmt.Errorf("invalid certificate mode %q", o.Cert.Mode))
	}
	if o.Cert.Mode == CertLetsEncrypt {
		if o.Cert.Name != "" {
			// certbot has an account already.
			if !certificateName.MatchString(o.Cert.Name) {
				errs = append(errs, fmt.Errorf("invalid name of the certificate %q", o.Cert.Name))
			}
		} else if err := ValidateEmail(o.Cert.Email); err != nil {
			errs = append(errs, err)
		} else if !o.Cert.AgreeTOS {
			errs = append(errs, errors.New("Let's Encrypt terms must be accepted"))
		}
		if o.Cert.Webroot != "" && (!filepath.IsAbs(o.Cert.Webroot) || ValidateSecretLine(o.Cert.Webroot) != nil) {
			errs = append(errs, fmt.Errorf("the directory of the web server %q isn't an absolute path", o.Cert.Webroot))
		}
	}
	if o.Cert.Mode == CertFiles {
		if o.Cert.CertFile == "" {
			errs = append(errs, errors.New("certificate file is empty"))
		}
		if o.Cert.KeyFile == "" {
			errs = append(errs, errors.New("key file is empty"))
		}
	}
	return errors.Join(errs...)
}
