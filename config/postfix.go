package config

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const (
	PostfixKeyMyDomain              = "mydomain"
	PostfixKeyVirtualMailboxMaps    = "virtual_mailbox_maps"
	PostfixKeySenderLoginMaps       = "smtpd_sender_login_maps"
	PostfixKeyVirtualMailboxBase    = "virtual_mailbox_base"
	PostfixKeyVirtualMailboxDomains = "virtual_mailbox_domains"
	PostfixKeyVirtualTransport      = "virtual_transport"
	PostfixKeySASLPath              = "smtpd_sasl_path"
	PostfixKeyRecipientDelimiter    = "recipient_delimiter"
	PostfixKeyMessageSizeLimit      = "message_size_limit"
)

const (
	// DefaultMailboxBase has the mailbox files if main.cf doesn't name a directory.
	DefaultMailboxBase = "/postfix"
	defaultSASLPort    = "65201"
	// defaultMessageSize is the one of postfix.
	defaultMessageSize = 10240000
)

// What postfix and gostfix both need is only set in main.cf, never in main.ini
// again: two settings could contradict each other.

// Postfix has the settings of main.cf. A missing one is "".
type Postfix map[string]string

// LoadPostfix reads main.cf.
func LoadPostfix(path string) (Postfix, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("unable to load postfix config: %w", err)
	}
	postfix, err := ParsePostfix(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return postfix, nil
}

// ParsePostfix follows the rules of postconf(5): a line that starts with a space
// continues the one before, "#" starts a comment only as the first character, and
// the last value of a setting counts.
func ParsePostfix(data []byte) (Postfix, error) {
	postfix, last, number := Postfix{}, "", 0
	for line := range strings.Lines(string(data)) {
		number++
		text := strings.TrimSpace(line)
		if text == "" || text[0] == '#' {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if last == "" {
				return nil, fmt.Errorf("line %d continues nothing", number)
			}
			postfix[last] = strings.TrimSpace(postfix[last] + " " + text)
			continue
		}
		key, value, ok := strings.Cut(text, "=")
		last = strings.TrimSpace(key)
		if !ok || last == "" {
			return nil, fmt.Errorf("line %d is not \"name = value\"", number)
		}
		postfix[last] = strings.TrimSpace(value)
	}
	return postfix, nil
}

// MailboxBase returns the directory of the mailbox files.
func MailboxBase(path string) (string, error) {
	postfix, err := LoadPostfix(path)
	if err != nil {
		return "", err
	}
	return cmp.Or(postfix[PostfixKeyVirtualMailboxBase], DefaultMailboxBase), nil
}

// SendersChecked tells if postfix takes the logins that may send with an address
// from the map that gostfix writes. master.cf may have the setting too.
func SendersChecked(postfix Postfix) bool {
	addresses := postfix[PostfixKeyVirtualMailboxMaps]
	if addresses == "" {
		return false
	}
	for _, name := range strings.FieldsFunc(postfix[PostfixKeySenderLoginMaps], func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		switch strings.TrimPrefix(name, "proxy:") {
		case addresses, "$" + PostfixKeyVirtualMailboxMaps, "${" + PostfixKeyVirtualMailboxMaps + "}", "$(" + PostfixKeyVirtualMailboxMaps + ")":
			return true
		}
	}
	return false
}

// RecipientDelimiter returns the characters that start the extension of an
// address, "" if there are no extensions.
func RecipientDelimiter(postfix Postfix) string {
	return postfix[PostfixKeyRecipientDelimiter]
}

// StripExtension returns bob@example.com for bob+shop@example.com if "+" is one of
// the delimiters. Like postfix it doesn't look at the first character.
func StripExtension(address, delimiters string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 || delimiters == "" {
		return address
	}
	start := strings.IndexAny(address[:at], delimiters)
	if start <= 0 {
		return address
	}
	return address[:start] + address[at:]
}

// MessageSizeLimit returns the largest message that postfix accepts, 0 if there
// is no limit.
func MessageSizeLimit(postfix Postfix) (int64, error) {
	value := postfix[PostfixKeyMessageSizeLimit]
	if value == "" {
		return defaultMessageSize, nil
	}
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil || limit < 0 {
		return 0, fmt.Errorf("%s is %q instead of a number", PostfixKeyMessageSizeLimit, value)
	}
	return limit, nil
}

// UsesLMTP tells if postfix passes new mail to gostfix directly. Otherwise it
// goes through mailbox files.
func UsesLMTP(postfix Postfix) bool {
	name, _, _ := strings.Cut(postfix[PostfixKeyVirtualTransport], ":")
	return name == "lmtp"
}

// lmtpPort returns the port that postfix delivers to, "" for mailbox files.
func lmtpPort(postfix Postfix) (string, error) {
	if !UsesLMTP(postfix) {
		return "", nil
	}
	transport := postfix[PostfixKeyVirtualTransport]
	port, ok := localPort(strings.TrimPrefix(strings.TrimPrefix(transport, "lmtp:"), "inet:"))
	if !ok {
		return "", fmt.Errorf("%s is %q, but gostfix only listens on this host: expected lmtp:inet:127.0.0.1:<port>", PostfixKeyVirtualTransport, transport)
	}
	return port, nil
}

// saslPort returns the port where postfix checks passwords. The setting may be
// missing in main.cf, because master.cf can have it too.
func saslPort(postfix Postfix) string {
	if address, ok := strings.CutPrefix(postfix[PostfixKeySASLPath], "inet:"); ok {
		if port, ok := localPort(address); ok {
			return port
		}
	}
	return defaultSASLPort
}

// localPort returns the port of an address that a server on 127.0.0.1 gets.
func localPort(address string) (string, bool) {
	address = strings.NewReplacer("[127.0.0.1]", "127.0.0.1", "[localhost]", "localhost").Replace(address)
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" && host != "localhost" {
		return "", false
	}
	number, err := strconv.Atoi(port)
	return port, err == nil && number > 0 && number < 65536
}
