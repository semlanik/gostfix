package wizard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"golang.org/x/term"
)

// ErrAborted is returned when the user leaves the wizard.
var ErrAborted = errors.New("aborted")

// FormIO tells the forms where to read and write. Accessible replaces the full
// screen forms with plain line based prompts.
type FormIO struct {
	In         io.Reader
	Out        io.Writer
	Accessible bool

	// back is true while the user returns to the previous field, see check.
	back *bool
}

// form prepares fio for the fields of one form.
func (fio FormIO) form() FormIO {
	fio.back = new(bool)
	return fio
}

// check wraps a validation function. huh validates also the field that is left
// backwards, and an error would lock the user in on the page of a wrong choice.
func check[T any](fio FormIO, validate func(T) error) func(T) error {
	return func(value T) error {
		if *fio.back {
			return nil
		}
		return validate(value)
	}
}

// trackBack sees every message before the form does.
func (fio FormIO) trackBack(_ tea.Model, msg tea.Msg) tea.Msg {
	if press, ok := msg.(tea.KeyPressMsg); ok {
		*fio.back = press.String() == "shift+tab"
	}
	return msg
}

const generatedPasswordLength = 20

// section is a page of the form.
type section struct {
	title, description string
	hidden             func() bool
	fields             []huh.Field
}

// lineReader hands out single bytes: every accessible prompt of huh creates its
// own buffered reader, which would swallow the answers to the next prompts.
type lineReader struct {
	r   io.Reader
	eof bool
}

func (l *lineReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, err := l.r.Read(p[:1])
	if err != nil {
		l.eof = true
	}
	return n, err
}

// ttyLineReader exposes the descriptor huh needs to read a hidden password.
type ttyLineReader struct {
	*lineReader
	fd uintptr
}

func (l ttyLineReader) Fd() uintptr { return l.fd }

// formInput is the terminal as input of a single form. Bubble Tea may leave a
// goroutine behind that waits for input and would take a key from the next form.
type formInput struct {
	*os.File
	done atomic.Bool
}

func (f *formInput) Read(p []byte) (int, error) {
	if f.done.Load() {
		return 0, io.EOF
	}
	return f.File.Read(p)
}

func (fio FormIO) terminal() (*os.File, bool) {
	f, ok := fio.In.(*os.File)
	return f, ok && term.IsTerminal(int(f.Fd()))
}

func (fio FormIO) run(ctx context.Context, sections []section) error {
	if fio.Accessible {
		return fio.runPrompts(ctx, sections)
	}

	in := fio.In
	if f, ok := fio.terminal(); ok {
		input := &formInput{File: f}
		defer input.done.Store(true)
		in = input
	}
	// WithProgramOptions replaces the options that were set before.
	err := newForm(sections).WithProgramOptions(tea.WithFilter(fio.trackBack)).
		WithInput(in).WithOutput(fio.Out).RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) || ctx.Err() != nil {
		return ErrAborted
	}
	return err
}

func newForm(sections []section) *huh.Form {
	groups := make([]*huh.Group, 0, len(sections))
	for _, s := range sections {
		group := huh.NewGroup(s.fields...).Title(s.title).Description(s.description)
		if s.hidden != nil {
			group.WithHideFunc(s.hidden)
		}
		groups = append(groups, group)
	}
	return huh.NewForm(groups...).WithTheme(huh.ThemeFunc(theme))
}

// runPrompts replaces the accessible mode of huh.Form, which ignores hidden
// groups and errors.
func (fio FormIO) runPrompts(ctx context.Context, sections []section) error {
	// Reading can't be interrupted, so it's left behind when ctx is done. The
	// terminal may be hiding a password at that moment.
	if f, ok := fio.terminal(); ok {
		if state, err := term.GetState(int(f.Fd())); err == nil {
			defer func() { _ = term.Restore(int(f.Fd()), state) }()
		}
	}
	done := make(chan error, 1)
	go func() { done <- fio.prompt(ctx, sections) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ErrAborted
	}
}

func (fio FormIO) prompt(ctx context.Context, sections []section) error {
	lines := &lineReader{r: fio.In}
	var in io.Reader = lines
	if f, ok := fio.terminal(); ok {
		in = ttyLineReader{lines, f.Fd()}
	}

	for _, s := range sections {
		if s.hidden != nil && s.hidden() {
			continue
		}
		fmt.Fprintf(fio.Out, "\n%s\n", s.title)
		if s.description != "" {
			fmt.Fprintln(fio.Out, s.description)
		}
		for _, field := range s.fields {
			field.WithTheme(huh.ThemeFunc(theme))
			field.Init()
			field.Focus()
			if err := runAccessible(field, fio.Out, in, lines); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ErrAborted
			}
		}
	}
	return nil
}

// runAccessible asks for a single field. A choice of huh panics if the input ends
// after a wrong answer.
func runAccessible(field huh.Field, out io.Writer, in io.Reader, lines *lineReader) (err error) {
	defer func() {
		if !lines.eof {
			return // with the panic, if there is one
		}
		_ = recover()
		err = ErrAborted
	}()
	return field.RunAccessible(out, in)
}

// input is a text field. Prompts keep the current value on an empty answer.
func (fio FormIO) input(title, description string, value *string, validate func(string) error) *huh.Input {
	field := huh.NewInput().Value(value)
	if !fio.Accessible {
		return field.Title(title).Description(description).Validate(check(fio, validate))
	}
	if description != "" {
		title += " (" + description + ")"
	}
	if *value != "" {
		title += " [" + *value + "]"
	}
	return field.
		Title(title + ":").             // TitleFunc has no effect in prompts
		Validate(func(s string) error { // never goes back
			if s == "" {
				s = *value
			}
			return validate(strings.TrimSpace(s))
		})
}

func (fio FormIO) password(title, description string, value *string, validate func(string) error) *huh.Input {
	field := huh.NewInput().Title(title).Description(description).Value(value).Validate(check(fio, validate))
	if fio.Accessible {
		if description != "" {
			field.Title(title + " (" + description + "):")
		} else {
			field.Title(title + ":")
		}
		if _, ok := fio.terminal(); !ok {
			return field // piped input, nothing to hide
		}
	}
	return field.EchoMode(huh.EchoModePassword)
}

// choice is a list to select from. Prompts keep the current value on an empty answer.
func choice[T comparable](fio FormIO, title string, value *T, options ...huh.Option[T]) *huh.Select[T] {
	if fio.Accessible {
		current := slices.IndexFunc(options, func(o huh.Option[T]) bool { return o.Value == *value })
		title += fmt.Sprintf(" [%d]", current+1)
	}
	return huh.NewSelect[T]().Title(title).Options(options...).Value(value)
}

// NormalizeDataDir expands "~" and makes the path absolute.
func NormalizeDataDir(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("the path is empty")
	}
	if s == "~" || strings.HasPrefix(s, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		s = filepath.Join(home, s[1:])
	}
	dir, err := filepath.Abs(s)
	if err != nil {
		return "", err
	}
	if dir == "/" {
		return "", errors.New("the root directory can't be used")
	}
	return dir, nil
}

// AskDataDir asks where the data of all containers is stored.
func AskDataDir(ctx context.Context, fio FormIO, def string) (string, error) {
	fio = fio.form()
	dir := def
	err := fio.run(ctx, []section{{
		title:       "Data directory",
		description: "Mail, database, certificates and configuration are stored here, outside of the containers.",
		fields: []huh.Field{fio.input("Path", "", &dir, func(s string) error {
			path, err := NormalizeDataDir(s)
			if err != nil {
				return err
			}
			_, err = InspectDataDir(path)
			return err
		})},
	}})
	if err != nil {
		return "", err
	}
	return NormalizeDataDir(dir)
}

// Confirm asks a yes/no question, the default is no.
func Confirm(ctx context.Context, fio FormIO, title, description string) (bool, error) {
	return ConfirmDefault(ctx, fio, title, description, false)
}

// ConfirmDefault asks a yes/no question, yes is the default answer.
func ConfirmDefault(ctx context.Context, fio FormIO, title, description string, yes bool) (bool, error) {
	fio = fio.form()
	err := fio.run(ctx, []section{{
		title:       "Confirmation",
		description: description,
		fields:      []huh.Field{huh.NewConfirm().Title(title).Value(&yes)},
	}})
	if err != nil { // a cancelled prompt may still write to yes
		return false, err
	}
	return yes, nil
}

// AskOptions asks everything except the data directory. The current values of o
// are the defaults. Empty passwords mean "generate", see FillPasswords.
func AskOptions(ctx context.Context, fio FormIO, r Runner, o *Options) error {
	fio = fio.form()
	mongoPort := strconv.Itoa(o.Mongo.Port)
	if o.Mongo.Port == 0 {
		mongoPort = "27017"
	}
	web := newWebAnswers(*o)
	// An external database is another one than the container has, so each has its
	// own answer. The wrong one would replace a password.
	usersInContainer, usersInExternal := true, o.TakeOver
	extra := strings.Join(o.User.ExtraEmails, ", ")
	stored := o.Mongo
	o.Mongo.Password = "" // of a server that may not be the one of the answers

	validPort := func(s string) error {
		_, err := ParsePort(s)
		return err
	}
	hostname := func() string {
		if o.Hostname == "" {
			return "mail." + o.Domain
		}
		return o.Hostname
	}
	yesNo := func(title string, value *bool, validate func(bool) error) *huh.Confirm {
		return huh.NewConfirm().Title(title).Value(value).Validate(check(fio, validate))
	}
	mongoMode := func(mode MongoMode) func() bool {
		return func() bool { return o.Mongo.Mode != mode }
	}
	certMode := func(mode CertMode) func() bool {
		return func() bool { return o.Cert.Mode != mode }
	}

	// answered returns o with the database of the answers.
	answered := func() Options {
		current := *o
		if current.Mongo.Mode == MongoExternal {
			current.Mongo.Port, _ = ParsePort(mongoPort)
		}
		return current
	}
	usersExist := func(current Options) bool {
		if current.Mongo.Mode == MongoExternal {
			return usersInExternal
		}
		return usersInContainer
	}
	needsUser := func() bool {
		current := answered()
		if current.mayHaveUsers() {
			current.setUserExists(usersExist(current))
		}
		return current.needsUser()
	}
	usersSection := func(mode MongoMode, exist *bool) section {
		return section{
			title:  "Users",
			hidden: func() bool { return o.Mongo.Mode != mode || !answered().mayHaveUsers() },
			fields: []huh.Field{
				yesNo("Does the database have its users already? They and their passwords stay as they are.", exist, func(bool) error { return nil }),
			},
		}
	}

	userPassword := userPasswordSection(fio, o)
	userPassword.hidden = func() bool { return !needsUser() }
	certificateFiles := certificateSection(fio, o, hostname)
	certificateFiles.hidden = certMode(CertFiles)
	certbot := newCertbotAnswers(o, hostname)

	err := fio.run(ctx, []section{
		{
			title: "Mail server",
			fields: []huh.Field{
				fio.input("Mail domain", "the part after @, for example example.com", &o.Domain, ValidateDomain),
				fio.input("Host name of this server", "empty = mail.<domain>, needs a public DNS record", &o.Hostname, emptyOr(ValidateDomain)),
			},
		},
		web.accessSection(fio),
		web.directSection(fio),
		web.serverSection(fio),
		{
			title: "Mail ports",
			fields: []huh.Field{
				fio.input("Address of this machine for the ports 25 and 587", allAddresses+" or an IP", &web.mail, func(s string) error {
					if s == allAddresses {
						return nil
					}
					return ValidateAddress(s)
				}),
				yesNo("Can mail programs send through port 587?", &web.submission, func(bool) error { return nil }),
			},
		},
		{
			title: "MongoDB",
			fields: []huh.Field{
				choice(fio, "Database server", &o.Mongo.Mode,
					huh.NewOption("Deploy a separate MongoDB container", MongoContainer),
					huh.NewOption("Use an existing MongoDB server", MongoExternal),
				),
			},
		},
		{
			title:  "MongoDB container",
			hidden: func() bool { return o.Mongo.Mode != MongoContainer || o.hasMongoPassword() },
			fields: []huh.Field{
				fio.password("Root password", "empty = generate", &o.Mongo.Password, ValidateSecretLine),
			},
		},
		{
			title:       "Existing MongoDB server",
			description: "localhost means the machine running Docker. The server has to accept connections from the Docker network, not only from 127.0.0.1.",
			hidden:      mongoMode(MongoExternal),
			fields: []huh.Field{
				fio.input("Address", "host name or IP", &o.Mongo.Host, ValidateMongoHost),
				fio.input("Port", "", &mongoPort, validPort),
				fio.input("User", "empty = no authentication", &o.Mongo.User, ValidateSecretLine),
				fio.password("Password", "empty = keep the stored one, if server and user are the same", &o.Mongo.Password, ValidateSecretLine),
			},
		},
		{
			title: "Mailboxes",
			fields: []huh.Field{
				choice(fio, "How are mailboxes handled?", &o.MailboxMode,
					huh.NewOption("One mailbox per account", MailboxSingle),
					huh.NewOption("Many mailboxes per account", MailboxMultiple),
				),
				choice(fio, "How does postfix pass new mail to gostfix?", &o.Delivery,
					huh.NewOption("Directly with LMTP, mail is only stored in the database", DeliveryLMTP),
					huh.NewOption("Through mailbox files in the data directory", DeliveryFile),
				),
				choice(fio, "May users encrypt their mailboxes?", &o.ForbidEncryption,
					huh.NewOption("Yes, each user decides. Without password and recovery key their mails are lost", false),
					huh.NewOption("No, mailboxes that are encrypted already stay encrypted", true),
				),
			},
		},
		usersSection(MongoContainer, &usersInContainer),
		usersSection(MongoExternal, &usersInExternal),
		{
			title: "Default user",
			fields: []huh.Field{
				fio.input("E-mail address", "also the login name", &o.User.Email, func(s string) error {
					return ValidateEmailIn(s, o.Domain)
				}),
				fio.input("Full name", "optional", &o.User.FullName, ValidateFullName),
			},
		},
		userPassword,
		{
			title:  "More mailboxes of the default user",
			hidden: func() bool { return o.MailboxMode != MailboxMultiple },
			fields: []huh.Field{
				fio.input("Addresses", "separated by commas, optional", &extra, func(s string) error {
					for _, email := range ParseEmailList(s) {
						if err := ValidateEmailIn(email, o.Domain); err != nil {
							return err
						}
						if email == o.User.Email {
							return fmt.Errorf("%s is the main address already", email)
						}
					}
					return nil
				}),
			},
		},
		{
			title: "Certificate",
			fields: []huh.Field{
				choice(fio, "TLS certificate for mail and web", &o.Cert.Mode,
					huh.NewOption("Let's Encrypt, with the certbot of this machine", CertLetsEncrypt),
					huh.NewOption("My own certificate files", CertFiles),
					huh.NewOption("Self-signed, for tests", CertSelfSigned),
				).Validate(check(fio, func(mode CertMode) error {
					if mode != CertLetsEncrypt {
						return nil
					}
					return CheckCertbot(ctx, r)
				})),
			},
		},
		{
			title:  "Let's Encrypt",
			hidden: certMode(CertLetsEncrypt),
			fields: []huh.Field{
				yesNo("Use the staging server (untrusted test certificates)?", &o.Cert.Staging, func(bool) error { return nil }),
			},
		},
		certbot.accountSection(fio),
		certbot.proofSection(fio),
		certbot.directorySection(fio),
		certificateFiles,
	})
	if err != nil {
		return err
	}

	o.Hostname = hostname()
	web.apply(o)
	certbot.apply()
	if o.Mongo.Mode == MongoExternal {
		o.Mongo.Port, _ = ParsePort(mongoPort)
		if o.Mongo.Password == "" && stored.Mode == MongoExternal && o.Mongo.User == stored.User && sameServer(o.database(), Options{Mongo: stored}.database()) {
			o.Mongo.Password = stored.Password
		}
	}
	if o.mayHaveUsers() {
		o.setUserExists(usersExist(*o))
	}
	o.User.ExtraEmails = nil
	if o.MailboxMode == MailboxMultiple {
		o.User.ExtraEmails = ParseEmailList(extra)
	}
	return nil
}

func emptyOr(validate func(string) error) func(string) error {
	return func(s string) error {
		if s == "" {
			return nil
		}
		return validate(s)
	}
}

func userPasswordSection(fio FormIO, o *Options) section {
	var repeated string
	return section{
		title: "Password of the default user",
		fields: []huh.Field{
			fio.password("Password", "8 to 72 characters, empty = generate", &o.User.Password, emptyOr(ValidatePassword)),
			fio.password("Repeat the password", "", &repeated, func(s string) error {
				if s != o.User.Password {
					return errors.New("the passwords differ")
				}
				return nil
			}),
		},
	}
}

func certificateSection(fio FormIO, o *Options, hostname func() string) section {
	return section{
		title:       "Certificate files",
		description: "PEM files, they are copied to the data directory.",
		fields: []huh.Field{
			fio.input("Certificate with chain", "", &o.Cert.CertFile, func(s string) error {
				_, err := os.Stat(s)
				return err
			}),
			fio.input("Private key", "", &o.Cert.KeyFile, func(s string) error {
				_, _, err := LoadKeyPair(o.Cert.CertFile, s, hostname(), time.Now())
				return err
			}),
		},
	}
}

// hasMongoPassword tells whether the database container was configured before.
// MongoDB applies the password only when it initializes an empty database.
func (o Options) hasMongoPassword() bool {
	o.Mongo.Mode = MongoContainer
	_, password := o.secretFiles()
	return !o.Fresh && usableSecret(filepath.Join(o.DataDir, password))
}

// FillPasswords generates the passwords left empty. It reports whether the one
// of the default user was generated and has to be shown.
func (o *Options) FillPasswords() (userGenerated bool, err error) {
	if o.Mongo.Mode == MongoContainer && o.Mongo.Password == "" && !o.hasMongoPassword() {
		if o.Mongo.Password, err = GeneratePassword(generatedPasswordLength); err != nil {
			return false, err
		}
	}
	if o.needsUser() && o.User.Password == "" {
		o.User.Password, err = GeneratePassword(generatedPasswordLength)
		return err == nil, err
	}
	return false, nil
}

// Summary describes the choices, without passwords.
func (o Options) Summary() string {
	var b strings.Builder
	line := func(name, format string, args ...any) {
		fmt.Fprintf(&b, "%-16s %s\n", name+":", fmt.Sprintf(format, args...))
	}
	line("Data directory", "%s", o.DataDir)
	line("Mail domain", "%s", o.Domain)
	if o.WebAddress == "" {
		line("Web interface", "https://%s", o.webAddress())
	} else {
		line("Web interface", "https://%s, through a web server of this machine to https://%s", o.Hostname, hostPort{o.WebAddress, o.WebPort})
	}
	mail := "ports 25 and 587"
	if o.NoSubmission {
		mail = "port 25, mail programs can't send"
	}
	if o.MailAddress != "" {
		mail += " on " + o.MailAddress
	}
	line("Mail server", "%s", mail)
	if o.Mongo.Mode == MongoContainer {
		line("MongoDB", "separate container")
	} else {
		host, port, rewritten := o.mongoAddress()
		address := net.JoinHostPort(o.Mongo.Host, strconv.Itoa(port))
		if rewritten {
			address += " on this machine (" + host + " in the container)"
		}
		line("MongoDB", "%s", address)
	}
	if o.MailboxMode == MailboxSingle {
		line("Mailboxes", "one per account")
	} else {
		line("Mailboxes", "many per account")
	}
	if o.Delivery == DeliveryLMTP {
		line("Delivery", "directly with LMTP")
	} else {
		line("Delivery", "through mailbox files")
	}
	if o.ForbidEncryption {
		line("Encryption", "users can't encrypt mailboxes")
	} else {
		line("Encryption", "users may encrypt their mailboxes")
	}
	if o.User.Email == "" {
		// a hand-written installation, it isn't known yet
	} else if o.needsUser() {
		line("Default user", "%s", o.User.Email)
	} else {
		line("Default user", "%s (exists, unchanged)", o.User.Email)
	}
	if len(o.User.ExtraEmails) > 0 {
		line("More mailboxes", "%s", strings.Join(o.User.ExtraEmails, ", "))
	}
	switch o.Cert.Mode {
	case CertLetsEncrypt:
		staging := ""
		if o.Cert.Staging {
			staging = " (staging)"
		}
		source := "new"
		if o.Cert.Name != "" {
			source = o.Cert.Name + " of the certbot of this machine"
		} else if o.Cert.Webroot != "" {
			source += ", certbot uses the web server with " + o.Cert.Webroot
		} else {
			source += ", certbot needs port 80"
		}
		line("Certificate", "Let's Encrypt for %s%s, %s", o.Hostname, staging, source)
	case CertFiles:
		line("Certificate", "%s", o.Cert.CertFile)
	case CertSelfSigned:
		line("Certificate", "self-signed for %s", o.Hostname)
	}
	return b.String()
}

func (o Options) webAddress() string {
	if o.WebPort == 443 {
		return o.Hostname
	}
	return net.JoinHostPort(o.Hostname, strconv.Itoa(o.WebPort))
}
