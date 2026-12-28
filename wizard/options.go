// Package wizard collects the answers needed to run gostfix and postfix in a
// container, writes the resulting configuration and starts the deployment.
package wizard

import (
	"net"
	"strconv"
	"strings"

	"gostfix/config"
)

type MongoMode string

const (
	MongoContainer MongoMode = "container" // deploy a separate MongoDB container
	MongoExternal  MongoMode = "external"  // use an existing server
)

// MailboxMode has the same values as the mailbox_mode key of main.ini.
type MailboxMode string

const (
	MailboxSingle   MailboxMode = config.MailboxModeSingle
	MailboxMultiple MailboxMode = config.MailboxModeMultiple
)

// DeliveryMode is how postfix passes new mail to gostfix, see virtual_transport in main.cf.
type DeliveryMode string

const (
	DeliveryLMTP DeliveryMode = "lmtp"
	DeliveryFile DeliveryMode = "file"
)

type CertMode string

const (
	CertLetsEncrypt CertMode = "letsencrypt"
	CertFiles       CertMode = "files"
	CertSelfSigned  CertMode = "selfsigned"
)

// Options are the answers of the user. Passwords are never serialized.
type Options struct {
	DataDir   string `json:"-"`
	SourceDir string `json:"sourceDir"`
	Domain    string `json:"domain"`
	Hostname  string `json:"hostname"`
	WebPort   int    `json:"webPort"`
	// WebAddress is the IP of this machine that a web server in front of gostfix
	// uses, "" if users connect directly.
	WebAddress string `json:"webAddress,omitempty"`
	// MailAddress is the IP of this machine for the ports 25 and 587, "" is all.
	MailAddress string `json:"mailAddress,omitempty"`
	// NoSubmission closes port 587, so mail programs can't send.
	NoSubmission bool         `json:"noSubmission,omitempty"`
	Mongo        MongoOptions `json:"mongo"`
	MailboxMode  MailboxMode  `json:"mailboxMode"`
	// ForbidEncryption keeps users from encrypting their mailboxes.
	ForbidEncryption bool         `json:"forbidEncryption,omitempty"`
	Delivery         DeliveryMode `json:"-"` // main.cf has it
	User             UserOptions  `json:"user"`
	Cert             CertOptions  `json:"cert"`
	// CreatedUser and CreatedIn are the default user and its database once a
	// deployment succeeded, see MarkUserCreated.
	CreatedUser string `json:"createdUser,omitempty"`
	CreatedIn   string `json:"createdIn,omitempty"`
	// Fresh is set if the data directory is moved away before anything is
	// written: its present content doesn't count.
	Fresh bool `json:"-"`
	// TakeOver is set if the installation wasn't made by the wizard.
	TakeOver bool `json:"-"`
	// Migrate converts the data to the format of the new image before anything
	// else uses it.
	Migrate bool `json:"-"`
	// Connected is set until a deployment with this database succeeded: it may be
	// one of an older gostfix. See MarkConnected.
	Connected bool `json:"connected,omitempty"`
	// Restoring is set while the user restores the external database to go back: until
	// that is finished the present installation may not fit to it.
	Restoring bool `json:"restoring,omitempty"`

	// The following describes the deployment instead of answers.

	Installed *Build `json:"installed,omitempty"`
	// Attempt is the installation before a run that hasn't finished, Previous
	// the last one with another image.
	Attempt  *Recovery `json:"attempt,omitempty"`
	Previous *Recovery `json:"previous,omitempty"`
	// Generated has the hashes of the configuration files as they were written.
	Generated map[string]string `json:"generated,omitempty"`
	// MongoTag is the installed image tag, "" if it is of the series of new
	// installations. In the file it is never empty, see findMongoTag.
	MongoTag string `json:"mongoTag,omitempty"`
	// MongoUpdate is set while an update of MongoDB hasn't finished.
	MongoUpdate *MongoUpdate `json:"mongoUpdate,omitempty"`
}

// MongoUpdate is what has to be known to finish an interrupted update of MongoDB.
type MongoUpdate struct {
	Counts map[string]int `json:"counts,omitzero"` // documents before it, nil: not counted yet
	Done   bool           `json:"done,omitempty"`  // only the services have to start
}

type MongoOptions struct {
	Mode     MongoMode `json:"mode"`
	Host     string    `json:"host,omitempty"`
	Port     int       `json:"port,omitempty"`
	User     string    `json:"user,omitempty"`
	Password string    `json:"-"`
}

type UserOptions struct {
	Email       string   `json:"email"`
	FullName    string   `json:"fullName"`
	ExtraEmails []string `json:"extraEmails,omitempty"`
	Password    string   `json:"-"`
}

type CertOptions struct {
	Mode     CertMode `json:"mode"`
	Email    string   `json:"email,omitempty"`
	AgreeTOS bool     `json:"agreeTos,omitempty"`
	Staging  bool     `json:"staging,omitempty"`
	CertFile string   `json:"certFile,omitempty"`
	KeyFile  string   `json:"keyFile,omitempty"`
	// Name is what certbot calls the certificate, "" if it has to be requested.
	Name string `json:"name,omitempty"`
	// Webroot is where the web server of this machine finds its files, "" if
	// certbot answers on port 80 itself.
	Webroot string `json:"webroot,omitempty"`
}

// Names of the services in compose.yaml.
const (
	serviceGostfix = "gostfix"
	serviceMongo   = "mongo"
	serviceCertbot = "certbot"
)

// Files relative to the data directory.
const (
	composeFile = "compose.yaml"
	stateFile   = "gostfixwizard.json"
)

// StateFile is written by SaveState.
const (
	StateFile   = stateFile
	ProjectName = projectName
	// ServiceGostfix is the name of the mail server in compose.yaml.
	ServiceGostfix = serviceGostfix
	ComposeFile    = composeFile
)

// imageTag is the image built from the source directory.
const imageTag = "gostfix:local"

// Tags of the images that aren't in use.
const (
	ImageLocal    = imageTag
	ImageNew      = "gostfix:new"      // built, not installed yet
	ImageAttempt  = "gostfix:attempt"  // of Options.Attempt
	ImagePrevious = "gostfix:previous" // of Options.Previous
	ImageCheck    = "gostfix:check"    // checks the data on the way back to an image that can't
)

func DefaultOptions() Options {
	return Options{
		WebPort:     443,
		Mongo:       MongoOptions{Mode: MongoContainer, Port: 27017},
		MailboxMode: MailboxSingle,
		Delivery:    DeliveryLMTP,
		Cert:        CertOptions{Mode: CertLetsEncrypt},
	}
}

// needsUser tells whether the deployment has to create the default user. An
// existing one keeps its password, it can be changed in the web interface.
func (o Options) needsUser() bool {
	return o.CreatedUser != o.User.Email || !o.knowsUser()
}

// knowsUser tells whether a user in the current database is known.
func (o Options) knowsUser() bool {
	return o.CreatedUser != "" && sameServer(o.CreatedIn, o.database())
}

// mayHaveUsers tells whether somebody has to say if the database has users: a
// user who is created again gets another password.
func (o Options) mayHaveUsers() bool {
	return !o.knowsUser() && (o.TakeOver || o.Mongo.Mode == MongoExternal || !o.Fresh && hasDatabase(o.DataDir))
}

// sameServer compares results of database. All names of this machine are the same.
func sameServer(a, b string) bool {
	normal := func(address string) string {
		host, port, err := net.SplitHostPort(address)
		if err == nil && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()) {
			return net.JoinHostPort("localhost", port)
		}
		return strings.ToLower(address)
	}
	return normal(a) == normal(b)
}

// MarkUserCreated remembers that the default user exists in the current database.
func (o *Options) setUserExists(exists bool) {
	o.CreatedUser, o.CreatedIn = "", ""
	if exists {
		o.MarkUserCreated()
	}
}

func (o *Options) MarkUserCreated() {
	o.CreatedUser, o.CreatedIn = o.User.Email, o.database()
}

func (o Options) database() string {
	if o.Mongo.Mode == MongoContainer {
		return string(MongoContainer)
	}
	return net.JoinHostPort(o.Mongo.Host, strconv.Itoa(o.Mongo.Port))
}

// MarkConnected is called with the answers, and with the options of the installation
// whose data stays, or nil. The format of a database is only known if that one used it.
func (o *Options) MarkConnected(before *Options) {
	if before != nil && o.SameDatabase(*before) {
		return
	}
	o.Connected = o.Mongo.Mode == MongoExternal || !o.Fresh && hasDatabase(o.DataDir)
}

// certName is the certbot lineage. Staging certificates get their own one, so
// that switching to production issues a new certificate.
func (o Options) certName() string {
	if o.Cert.Staging {
		return o.Hostname + "-staging"
	}
	return o.Hostname
}

// secretFiles returns the MongoDB credentials files relative to the data
// directory. Both modes have their own, switching between them loses nothing.
func (o Options) secretFiles() (user, password string) {
	prefix := "secrets/" + string(o.Mongo.Mode)
	return prefix + "-dbuser", prefix + "-dbpassword"
}
