package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// Problem is something missing or broken. Path is relative to the data
// directory, or empty.
type Problem struct{ Path, Text string }

// Missing tells what a repair has to ask, because it can't be restored.
type Missing struct{ UserPassword, MongoPassword, Certificate, Certbot bool }

// Inspection is the condition of an installation.
type Inspection struct {
	Options  Options // stored answers, or recovered ones if !StateOK
	StateOK  bool
	Problems []Problem
	Notes    []string // worth knowing, not repaired
	Blocked  string   // why it can't be repaired
	Locked   string   // why nothing may be changed
	Ask      Missing
	Versions Versions
	Adoption *Adoption // set if compose.yaml was written by hand

	mongoTag  string // of the official MongoDB image in compose.yaml, or ""
	imageGone bool   // the one of gostfix
}

// AddVersions adds what is known about the installed gostfix and the source.
func (i *Inspection) AddVersions(v Versions) {
	i.Versions = v
	if a := i.Options.Attempt; a != nil {
		i.problem("", "the last change didn't finish, %s was the last that worked", a.Name())
	}
}

func (i *Inspection) problem(path, format string, args ...any) {
	i.Problems = append(i.Problems, Problem{path, fmt.Sprintf(format, args...)})
}

// Broken tells whether a file is among the problems.
func (i Inspection) Broken(path string) bool {
	return slices.ContainsFunc(i.Problems, func(p Problem) bool { return p.Path == path })
}

// Note adds something that the user should know.
func (i *Inspection) Note(text string) { i.note("%s", text) }

func (i *Inspection) note(format string, args ...any) {
	i.Notes = append(i.Notes, fmt.Sprintf(format, args...))
}

// Inspect checks the files of an installation without changing anything.
func Inspect(dir string, now time.Time) (Inspection, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return Inspection{}, err
	}
	var i Inspection
	i.checkState(dir)
	if mode := info.Mode().Perm(); mode&0077 != 0 {
		i.problem("", "the data directory is accessible by other users (mode %o)", mode)
	}
	if i.Adoption, err = FindAdoption(dir); err != nil {
		return i, err
	}
	if i.Adoption != nil {
		// Everything is written again, so only the data counts.
		i.Problems = nil
		i.checkData()
		if found := RecoverOptions(dir).Mongo; i.StateOK && i.Options.Mongo.Password == "" && i.Options.Mongo.User == found.User {
			// Taking over was interrupted before it copied the password.
			i.Options.Mongo.Password = found.Password
		}
		i.note("this installation wasn't made by gostfixwizard. Taking it over makes it a normal one, so that the wizard can update it")
		i.Ask = Missing{}
		if i.Adoption.Conflict != "" {
			i.note("it can't be taken over: %s", i.Adoption.Conflict)
		} else if len(i.Adoption.Moved) > 0 {
			i.note("these settings would move to %s: %s", overrideFile, strings.Join(i.Adoption.Moved, ", "))
		}
		return i, nil
	}
	if err := i.checkConfig(); err != nil {
		return i, err
	}
	i.checkSecrets()
	i.checkData()
	i.checkCertificate(now)
	return i, nil
}

func (i *Inspection) checkState(dir string) {
	o, err := LoadState(dir)
	if err == nil {
		check := o
		if check.needsUser() {
			check.User.Password = strings.Repeat("x", 8) // asked later
		}
		err = check.Validate()
	}
	if err == nil {
		i.Options, i.StateOK = o, true
		return
	}
	i.Options = RecoverOptions(dir)
	if errors.Is(err, fs.ErrNotExist) {
		i.problem(stateFile, "%s with your answers is missing", stateFile)
	} else {
		i.problem(stateFile, "%s with your answers is broken: %s", stateFile, oneLine(err))
	}
}

func (i *Inspection) checkConfig() error {
	i.checkMongoTag()
	for _, f := range generatedFiles {
		want, err := f.render(i.Options)
		if err != nil {
			return fmt.Errorf("%s: %w", f.path, err)
		}
		got, err := os.ReadFile(filepath.Join(i.Options.DataDir, f.path))
		if err == nil {
			err = f.check(got, want)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			i.problem(f.path, "%s is missing", f.path)
		case err != nil:
			i.problem(f.path, "%s: %s", f.path, oneLine(err))
		case !bytes.Equal(got, want):
			i.note("%s was changed by hand or written by another version, restoring leaves it as it is", f.path)
		}
	}
	return nil
}

// checkMongoTag tells which MongoDB stays: its update is a separate step, see
// CanUpdateMongo.
func (i *Inspection) checkMongoTag() {
	o := i.Options
	if o.Mongo.Mode != MongoContainer {
		return
	}
	data, _ := os.ReadFile(filepath.Join(o.DataDir, composeFile))
	i.mongoTag, _ = MongoImageTag(data)
	switch {
	case !i.StateOK && MongoTag(data) == "" && hasDatabase(o.DataDir):
		i.note("the version of MongoDB is lost with %[1]s and %[2]s, MongoDB %[3]s is assumed. If it doesn't start afterwards, the database belongs to another version and is unharmed: answer no when going back is offered, set the image of the service %[4]s in %[1]s to that version, for example mongo:%[5]s, and run gostfixwizard again",
			composeFile, stateFile, o.MongoTag, serviceMongo, defaultMongoTag)
	case o.MongoTag != "":
		i.note("MongoDB %s is installed and stays, this gostfix is made for MongoDB %s", o.MongoTag, defaultMongoTag)
	}
}

// CanUpdateMongo tells whether the MongoDB container can be updated, or an
// interrupted update can be finished, and from which image tag.
func (i Inspection) CanUpdateMongo() (from string, ok bool) {
	o := i.Options
	if !i.StateOK || i.Blocked != "" || i.Locked != "" || i.imageGone || !i.Versions.Checked || o.Mongo.Mode != MongoContainer {
		return "", false
	}
	if o.MongoUpdate != nil {
		if o.Attempt == nil {
			return "", false
		}
		return o.Attempt.Mongo, true
	}
	// Everything has to work before, so that a failure has one cause. Without a
	// format gostfix can't check the data.
	if o.Attempt != nil || len(i.Problems) > 0 || i.Versions.Older() || i.Versions.Installed.Format == 0 || !updatableMongo(i.mongoTag) {
		return "", false
	}
	return i.mongoTag, true
}

// Major versions that the wizard can update.
const firstMongoMajor = 7

func updatableMongo(tag string) bool {
	major := mongoMajor(tag)
	return major >= firstMongoMajor && major < mongoMajor(defaultMongoTag)
}

func mongoMajor(tag string) int {
	major, _ := strconv.Atoi(leadingDigits(tag))
	return major
}

// mongoNote tells how another MongoDB can be updated, or why it can't.
func (i Inspection) mongoNote() string {
	o, v := i.Options, i.Versions
	_, can := i.CanUpdateMongo()
	switch {
	case i.Locked != "" || !v.Checked:
		return ""
	case o.MongoUpdate != nil && o.Attempt != nil:
		if can || v.Back != nil {
			return ""
		}
		return fmt.Sprintf(`The update of MongoDB didn't finish and an image of gostfix is gone, so the wizard can neither finish it nor go back. By hand: run "docker compose down" in %[1]s, move the directory away, and copy the backup to its place as root with "cp -a %[2]s %[1]s". If the directory is a mount point, replace its content instead. Then run gostfixwizard again, it builds the image`, o.DataDir, o.Attempt.Backup)
	case o.MongoTag == "" || mongoMajor(o.MongoTag) >= mongoMajor(defaultMongoTag):
		return ""
	case can:
		return "MongoDB can be updated, that is a choice of its own"
	case i.mongoTag == "" && i.Broken(composeFile):
		return "repair the installation first, then update MongoDB"
	case i.mongoTag == "":
		return "the wizard only updates MongoDB if it is the official image with a version, like mongo:8"
	case mongoMajor(o.MongoTag) < firstMongoMajor:
		return "the wizard only updates MongoDB 7.0 and later"
	case v.Older() || i.Blocked != "":
		return ""
	case v.Installed.Format == 0:
		return "Update gostfix first, then MongoDB: the installed gostfix can't check the data"
	}
	return "repair the installation first, then update MongoDB"
}

func (i *Inspection) checkSecrets() {
	o := i.Options
	user, password := o.secretFiles()
	for _, path := range []string{user, password} {
		full := filepath.Join(o.DataDir, path)
		ok := usableSecret(full)
		if o.Mongo.Mode == MongoExternal { // empty without authentication
			_, err := os.ReadFile(full)
			ok = err == nil
		}
		if ok {
			continue
		}
		i.problem(path, "%s with the MongoDB credentials is missing or unusable", path)
		if o.Mongo.Mode == MongoExternal && path == password && o.Mongo.User != "" {
			i.Ask.MongoPassword = true
		}
	}
	if err := checkLostPassword(o); err != nil {
		i.Blocked = err.Error()
	}
}

func (i *Inspection) checkData() {
	o := &i.Options
	for _, d := range []struct{ path, text string }{
		{"mail", "the mail directory is missing: all received mail is lost"},
		{"queue", "the postfix queue directory is missing: mail that wasn't delivered yet is lost"},
	} {
		if info, err := os.Stat(filepath.Join(o.DataDir, d.path)); err != nil || !info.IsDir() {
			i.problem(d.path, "%s", d.text)
		}
	}

	deployed := o.CreatedUser != ""
	if o.Mongo.Mode == MongoContainer && deployed {
		entries, err := os.ReadDir(filepath.Join(o.DataDir, "db"))
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			i.note("the database directory can't be checked: %v", err)
		case len(entries) == 0:
			i.problem("db", "the database is missing: all users and mailboxes have to be created again")
			o.CreatedUser, o.CreatedIn = "", ""
		}
	} else if i.StateOK && !deployed {
		i.problem("", "the last deployment wasn't finished: the default user may not exist")
	}
	i.Ask.UserPassword = i.StateOK && o.needsUser()
}

func (i *Inspection) checkCertificate(now time.Time) {
	o := &i.Options
	cert, key := filepath.Join(o.DataDir, certFile), filepath.Join(o.DataDir, keyFile)
	_, _, err := LoadKeyPair(cert, key, o.Hostname, now)
	if errors.Is(err, fs.ErrPermission) {
		i.note("the certificate can't be checked, it belongs to root")
	} else if err != nil {
		i.problem(certFile, "the certificate can't be used: %s", oneLine(err))
	} else if _, _, soon := LoadKeyPair(cert, key, o.Hostname, now.Add(renewBefore)); soon != nil {
		i.note("the certificate expires within 30 days")
	}
	switch o.Cert.Mode {
	case CertLetsEncrypt:
		i.checkLetsEncrypt(now)
	case CertFiles:
		if _, _, original := LoadKeyPair(o.Cert.CertFile, o.Cert.KeyFile, o.Hostname, now); original != nil {
			i.Ask.Certificate = err != nil
			if err == nil {
				o.Cert.CertFile, o.Cert.KeyFile = cert, key
			}
		}
	}
}

// checkLetsEncrypt looks at the certbot of this machine.
func (i *Inspection) checkLetsEncrypt(now time.Time) {
	o := &i.Options
	name, err := FindCertificate(*o, now)
	hook, hookErr := "", error(nil)
	if err == nil && name != "" {
		hook, hookErr = HookOf(o.DataDir)
	}
	if err = errors.Join(err, hookErr); err != nil {
		i.note("the renewal of the certificate can't be checked: %s", oneLine(err))
		return
	}
	o.Cert.Name = name
	if name == "" {
		i.Ask.Certbot = true
		i.problem("", "the certbot of this machine has no valid certificate for %s", o.Hostname)
	} else if hook != name {
		i.problem("", "gostfix doesn't get the certificate when certbot renews it")
	}
}

// AddContainers adds what Docker knows about the installation.
func (i *Inspection) AddContainers(containers []Container, imageExists bool) {
	i.imageGone = !imageExists
	if !imageExists {
		image := imageTag
		if i.Adoption != nil {
			image = i.Adoption.Image
		}
		i.problem("", "the image %s is missing", image)
	}
	services := []string{serviceGostfix}
	if i.Options.Mongo.Mode == MongoContainer {
		services = append(services, serviceMongo)
	}
	for _, service := range services {
		index := slices.IndexFunc(containers, func(c Container) bool { return c.Service == service && !c.OneOff })
		if index < 0 {
			i.problem("", "the container of %s is missing", service)
		} else if !containers[index].Running {
			i.problem("", "the container of %s isn't running", service)
		}
	}
	var others []string
	for _, c := range containers {
		if c.Dir != i.Options.DataDir && !slices.Contains(others, c.Dir) {
			others = append(others, c.Dir)
			i.note("containers of another data directory exist, they are replaced by every change: %s", c.Dir)
		}
	}
}

// NoContainers is called instead if Docker doesn't answer.
func (i *Inspection) NoContainers(reason error) {
	i.Locked = fmt.Sprintf("Docker doesn't answer (%v), so the mail server may be running. Start Docker, or get access to it, to change this installation.", reason)
}

// Report describes the installation as plain text.
func (i Inspection) Report() string {
	return i.report(func(_ lipgloss.Style, text ...string) string { return strings.Join(text, " ") })
}

// WriteReport prints the report with a highlighted comparison of the versions.
// Only a terminal gets colors.
func (i Inspection) WriteReport(out io.Writer) error {
	_, err := lipgloss.Fprintln(out, i.report(lipgloss.Style.Render))
	return err
}

func (i Inspection) report(render func(lipgloss.Style, ...string) string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", i.Options.Summary())
	if !i.StateOK && i.Adoption == nil {
		b.WriteString("Your answers are lost, the values above were read from the other files or are defaults.\n\n")
	}
	if v := i.Versions; v.Checked {
		fmt.Fprintf(&b, "%-16s %s\n%-16s %s\n", "Installed:", v.Installed, "This source:", v.Source)
		if text, good := i.comparison(); text != "" {
			style := attentionStyle
			if good {
				style = goodStyle
			}
			b.WriteString(render(style, text) + "\n")
		}
		b.WriteString("\n")
	}
	if len(i.Problems) == 0 {
		if i.Adoption == nil {
			b.WriteString("The configuration is valid and complete. The content of mail and database wasn't checked.\n")
		}
	} else {
		b.WriteString("Missing or broken:\n")
		for _, p := range i.Problems {
			fmt.Fprintf(&b, "  - %s\n", p.Text)
		}
	}
	notes := slices.Clone(i.Notes)
	if note := i.mongoNote(); note != "" {
		notes = append(notes, note)
	}
	if len(notes) > 0 {
		b.WriteString("Notes:\n")
		for _, note := range notes {
			fmt.Fprintf(&b, "  - %s\n", note)
		}
	}
	for _, reason := range []string{i.Blocked, i.Locked} {
		if reason != "" {
			fmt.Fprintf(&b, "\n%s\n", reason)
		}
	}
	return b.String()
}

// comparison compares the source with the installed gostfix in one line, "" if
// there is nothing to say. good tells that nothing needs attention.
func (i Inspection) comparison() (text string, good bool) {
	v := i.Versions
	switch {
	case i.Options.Attempt != nil:
		// The image may be the new one, but it never worked.
		return "", false
	case v.Same():
		return "gostfix is up to date.", true
	case v.Older():
		return "This source is older: it can't use the data of the installed version. Update the source to change this installation.", false
	case v.Undecided():
		return "It isn't known which one is newer: this source doesn't have the installed commit, or its history is incomplete. \"git fetch\" may help, in a shallow clone \"git fetch --unshallow\".", false
	}
	return strings.TrimSuffix(v.Distance.report(), "\n"), v.Distance.Added > 0 && v.Distance.Missing == 0
}

// Repair selects the planned files that are missing or broken, and the state.
func (i Inspection) Repair(files []File) []File {
	if !i.StateOK {
		return files
	}
	broken := map[string]bool{stateFile: true}
	for _, p := range i.Problems {
		broken[p.Path] = true
	}
	broken[keyFile] = broken[certFile] // only a pair works
	return slices.DeleteFunc(slices.Clone(files), func(f File) bool { return !broken[f.Path] })
}

// oneLine shortens joined errors for a list.
func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }
