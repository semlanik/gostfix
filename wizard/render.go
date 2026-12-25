package wizard

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"gostfix/config"
)

const (
	mongoPort = 27017
	// dockerHost is the host of the Docker daemon as seen from a container.
	dockerHost = "host.docker.internal"
)

//go:embed master.cf
var masterCF []byte

const mainIni = `web_port = 65200
postfix_config = /etc/postfix/main.cf
service_config = data/gostfix.json
attachments_path = /postfix/attachments
registration_enabled = false
mailbox_mode = %s
mailbox_encryption = %s

[web]
session_expire_time = 24h
tls_cert = /run/gostfix/tls/cert.pem
tls_key = /run/gostfix/tls/key.pem
`

// Users sign in at the port submission only, see master.cf. Its map of logins is
// the one of the mailboxes: gostfix writes the owners of the addresses to it.
const mainCF = `compatibility_level = 3.6
myhostname = %[1]s
mydomain = %[2]s
myorigin = $mydomain
mydestination =
mynetworks = 127.0.0.0/8
inet_interfaces = all
inet_protocols = ipv4
smtpd_banner = $myhostname ESMTP
biff = no
alias_maps =
alias_database =
local_recipient_maps =
message_size_limit = 26214400
mailbox_size_limit = 0
always_add_missing_headers = yes
maillog_file = /dev/stdout
virtual_mailbox_domains = %[2]s
virtual_mailbox_base = /postfix
virtual_mailbox_maps = lmdb:/postfix/vmailbox
virtual_transport = %[3]s
gostfix_destination_recipient_limit = 1
lmtp_destination_concurrency_limit = 2
lmtp_line_length_limit = 0
minimal_backoff_time = 60s
queue_run_delay = 60s
smtpd_tls_cert_file = /etc/postfix/tls/cert.pem
smtpd_tls_key_file = /etc/postfix/tls/key.pem
smtpd_tls_security_level = may
smtpd_tls_auth_only = yes
smtp_tls_security_level = may
smtp_tls_CAfile = /etc/ssl/certs/ca-certificates.crt
smtpd_sasl_type = dovecot
smtpd_sasl_path = inet:127.0.0.1:65201
smtpd_sasl_security_options = noanonymous
smtpd_sender_login_maps = lmdb:/postfix/vmailbox
smtpd_helo_required = yes
disable_vrfy_command = yes
smtpd_relay_restrictions = permit_mynetworks,reject_unauth_destination
smtpd_recipient_restrictions = permit_mynetworks,reject_unauth_destination,reject_unlisted_recipient
`

func RenderMainIni(o Options) ([]byte, error) {
	encryption := config.EncryptionAllowed
	if o.ForbidEncryption {
		encryption = config.EncryptionForbidden
	}
	return fmt.Appendf(nil, mainIni, o.MailboxMode, encryption), nil
}

// RenderServiceConfig returns the database configuration. The credentials are
// passed as Docker secrets instead.
func RenderServiceConfig(o Options) ([]byte, error) {
	type server struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	type database struct {
		Type     string `json:"type"`
		Internal server `json:"internal"`
		External server `json:"external"`
	}
	host, port, _ := o.mongoAddress()
	address := server{Host: host, Port: port}
	data, err := json.MarshalIndent(struct {
		UseExternal bool                `json:"useExternal"`
		Databases   map[string]database `json:"databases"`
		Services    struct{}            `json:"services"`
	}{
		Databases: map[string]database{"gostfix": {Type: "mongodb", Internal: address, External: address}},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func RenderPostfixMain(o Options) ([]byte, error) {
	transport := "gostfix:"
	if o.Delivery == DeliveryLMTP {
		transport = "lmtp:inet:127.0.0.1:65202"
	}
	return fmt.Appendf(nil, mainCF, o.Hostname, o.Domain, transport), nil
}

func RenderPostfixMaster(o Options) ([]byte, error) {
	return bytes.Clone(masterCF), nil
}

// mongoAddress returns the MongoDB address as seen from the gostfix container.
// The local host of the user is another machine there, so it's rewritten.
func (o Options) mongoAddress() (host string, port int, rewritten bool) {
	if o.Mongo.Mode == MongoContainer {
		return serviceMongo, mongoPort, false
	}
	if strings.EqualFold(o.Mongo.Host, "localhost") || net.ParseIP(o.Mongo.Host).IsLoopback() {
		return dockerHost, o.Mongo.Port, true
	}
	return o.Mongo.Host, o.Mongo.Port, false
}
