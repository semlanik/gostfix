package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Problem is something missing or broken. Path is relative to the data
// directory, or empty.
type Problem struct{ Path, Text string }

// Missing tells what a repair has to ask, because it can't be restored.
type Missing struct{ UserPassword, MongoPassword, Certificate bool }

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

// checkMongoTag keeps the major version of an existing database: MongoDB can't
// skip one, so its update is a separate step.
func (i *Inspection) checkMongoTag() {
	data, err := os.ReadFile(filepath.Join(i.Options.DataDir, composeFile))
	if err != nil {
		return
	}
	tag := MongoTag(data)
	if tag == "" {
		return
	}
	i.Options.MongoTag = ""
	if !SameMajor(tag, defaultMongoTag) {
		i.Options.MongoTag = tag
		i.note("MongoDB %s is installed and stays, this gostfix is made for MongoDB %s: it has to be updated separately, one major version at a time", tag, defaultMongoTag)
	}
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
	if o.Cert.Mode == CertLetsEncrypt {
		i.checkLetsEncrypt()
		return
	}
	cert, key := filepath.Join(o.DataDir, certFile), filepath.Join(o.DataDir, keyFile)
	_, _, err := LoadKeyPair(cert, key, o.Hostname, now)
	if err != nil {
		i.problem(certFile, "the certificate can't be used: %s", oneLine(err))
	} else if _, _, soon := LoadKeyPair(cert, key, o.Hostname, now.Add(renewBefore)); soon != nil {
		i.note("the certificate expires within 30 days")
	}
	if o.Cert.Mode == CertFiles {
		if _, _, original := LoadKeyPair(o.Cert.CertFile, o.Cert.KeyFile, o.Hostname, now); original != nil {
			i.Ask.Certificate = err != nil
			if err == nil {
				o.Cert.CertFile, o.Cert.KeyFile = cert, key
			}
		}
	}
}

func (i *Inspection) checkLetsEncrypt() {
	live := filepath.Join(i.Options.DataDir, "letsencrypt", "live", i.Options.certName())
	for _, name := range []string{"fullchain.pem", "privkey.pem"} {
		_, err := os.Stat(filepath.Join(live, name)) // follows the link to the archive
		if errors.Is(err, fs.ErrPermission) {
			i.note("the Let's Encrypt certificate can't be checked, its directory belongs to root")
			return
		}
		if err != nil {
			i.problem("letsencrypt", "the Let's Encrypt certificate of %s is missing", i.Options.certName())
			return
		}
	}
}

// AddContainers adds what Docker knows about the installation.
func (i *Inspection) AddContainers(containers []Container, imageExists bool) {
	if !imageExists {
		i.problem("", "the image %s is missing", imageTag)
	}
	services := []string{serviceGostfix}
	if i.Options.Mongo.Mode == MongoContainer {
		services = append(services, serviceMongo)
	}
	if i.Options.Cert.Mode == CertLetsEncrypt {
		services = append(services, serviceCertbot)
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

func (i Inspection) Report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", i.Options.Summary())
	if !i.StateOK {
		b.WriteString("Your answers are lost, the values above were read from the other files or are defaults.\n\n")
	}
	if v := i.Versions; v.Checked {
		fmt.Fprintf(&b, "%-16s %s\n%-16s %s\n", "Installed:", v.Installed, "This source:", v.Source)
		switch {
		case i.Options.Attempt != nil:
			// The image may be the new one, but it never worked.
		case v.Same():
			b.WriteString("gostfix is up to date.\n")
		case v.Older():
			b.WriteString("This source is older: it can't use the data of the installed version. Update the source to change this installation.\n")
		}
		b.WriteString("\n")
	}
	if len(i.Problems) == 0 {
		b.WriteString("The configuration is valid and complete. The content of mail and database wasn't checked.\n")
	} else {
		b.WriteString("Missing or broken:\n")
		for _, p := range i.Problems {
			fmt.Fprintf(&b, "  - %s\n", p.Text)
		}
	}
	if len(i.Notes) > 0 {
		b.WriteString("Notes:\n")
		for _, note := range i.Notes {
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
