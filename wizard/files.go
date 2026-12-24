package wizard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	certFile = "certs/fullchain.pem"
	keyFile  = "certs/privkey.pem"
	// renewBefore is the remaining validity that makes a repeated setup replace
	// the self-signed certificate.
	renewBefore = 30 * 24 * time.Hour
)

// File is a file to be written, Path is relative to the data directory.
type File struct {
	Path string
	Data []byte
	Mode os.FileMode
	Keep bool // never replace an existing file
}

type DirState int

const (
	DirNew       DirState = iota // missing or empty
	DirInstalled                 // has files of a previous run
	DirForeign                   // has other content
)

// InspectDataDir tells what the directory contains.
func InspectDataDir(dir string) (DirState, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0 {
		return DirNew, nil
	}
	if err != nil {
		return DirForeign, err
	}
	for _, entry := range entries {
		if entry.Name() == stateFile {
			return DirInstalled, nil
		}
	}
	if generated(dir) {
		return DirInstalled, nil
	}
	return DirForeign, nil
}

// generated recognizes an installation that lost its state file, or that was
// written by hand.
func generated(dir string) bool {
	if a, err := FindAdoption(dir); err == nil && a != nil {
		return true
	}
	if data, err := os.ReadFile(filepath.Join(dir, composeFile)); err == nil {
		if compose, err := readCompose(data); err == nil && compose.Services[serviceGostfix].Image == imageTag {
			return true
		}
	}
	for _, name := range []string{"main.ini", "gostfix.json", "main.cf", "master.cf"} {
		if !exists(filepath.Join(dir, "config", name)) {
			return false
		}
	}
	return true
}

// LoadState returns the answers of the previous run.
func LoadState(dir string) (Options, error) {
	o := DefaultOptions()
	data, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		return o, err
	}
	if err := json.Unmarshal(data, &o); err != nil {
		return o, fmt.Errorf("%s: %w", filepath.Join(dir, stateFile), err)
	}
	o.DataDir = dir
	o.findDelivery()
	o.findMongoTag()

	if o.Mongo.Mode == MongoExternal {
		_, password := o.secretFiles()
		if data, err := os.ReadFile(filepath.Join(dir, password)); err == nil {
			o.Mongo.Password = string(data)
		}
	}
	// The original certificate may be gone, its copy is still there.
	if o.Cert.Mode == CertFiles && !(exists(o.Cert.CertFile) && exists(o.Cert.KeyFile)) {
		cert, key := filepath.Join(dir, certFile), filepath.Join(dir, keyFile)
		if exists(cert) && exists(key) {
			o.Cert.CertFile, o.Cert.KeyFile = cert, key
		}
	}
	return o, nil
}

func SaveState(dir string, o Options) error {
	file, err := stateOf(o)
	if err != nil {
		return err
	}
	return WriteFiles(dir, []File{file})
}

// ForgetState leaves an installation without the answers of the wizard, as it
// was before the wizard took it over.
func ForgetState(dir string) error {
	if err := os.Remove(filepath.Join(dir, stateFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(dir)
}

func stateOf(o Options) (File, error) {
	if o.MongoTag == "" {
		o.MongoTag = defaultMongoTag // later versions have another one
	}
	data, err := json.MarshalIndent(o, "", "  ")
	return File{Path: stateFile, Data: append(data, '\n'), Mode: 0600}, err
}

// Plan returns the files of the deployment without writing anything.
func Plan(o Options, now time.Time) ([]File, error) {
	var files []File
	for _, f := range generatedFiles {
		data, err := f.render(o)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.path, err)
		}
		files = append(files, File{Path: f.path, Data: data, Mode: 0644})
	}

	for _, plan := range []func(Options, time.Time) ([]File, error){planSecrets, planCertificate} {
		more, err := plan(o, now)
		if err != nil {
			return nil, err
		}
		files = append(files, more...)
	}

	// The state is written last, so it only describes complete setups.
	o.Generated = Recorded(o.Generated, files)
	state, err := stateOf(o)
	if err != nil {
		return nil, err
	}
	return append(files, state), nil
}

func planSecrets(o Options, _ time.Time) ([]File, error) {
	userPath, passwordPath := o.secretFiles()
	user, container := o.Mongo.User, o.Mongo.Mode == MongoContainer
	if container {
		user = "root"
		if err := checkDatabasePassword(o, passwordPath); err != nil {
			return nil, err
		}
	}
	// Processes in the containers that aren't root read these files, the parent
	// directory protects them on the host.
	secret := func(path, value string) File {
		full := filepath.Join(o.DataDir, path)
		keep := container && (usableSecret(full) || !exists(full))
		return File{Path: path, Data: []byte(value), Mode: 0644, Keep: keep}
	}
	return []File{secret(userPath, user), secret(passwordPath, o.Mongo.Password)}, nil
}

func usableSecret(path string) bool {
	data, err := os.ReadFile(path)
	return err == nil && len(data) > 0
}

// checkDatabasePassword makes sure that the database gets a password that works:
// MongoDB only applies it when it creates the database.
func checkDatabasePassword(o Options, passwordPath string) error {
	if err := checkLostPassword(o); err != nil {
		return err
	}
	if o.Mongo.Password == "" && (o.Fresh || !usableSecret(filepath.Join(o.DataDir, passwordPath))) {
		return errors.New("the MongoDB password is empty")
	}
	return nil
}

// checkLostPassword returns an error if the database can't be opened any more.
func checkLostPassword(o Options) error {
	_, password := o.secretFiles()
	path := filepath.Join(o.DataDir, password)
	if o.Mongo.Mode != MongoContainer || o.Fresh || usableSecret(path) {
		return nil
	}
	if db := filepath.Join(o.DataDir, "db"); hasDatabase(o.DataDir) {
		return fmt.Errorf("%s already has a database, but its password file %s is missing or unusable: restore the file from a backup", db, path)
	}
	return nil
}

// hasDatabase also reports one that can't be read.
func hasDatabase(dir string) bool {
	entries, err := os.ReadDir(filepath.Join(dir, "db"))
	return len(entries) > 0 || err != nil && !errors.Is(err, fs.ErrNotExist)
}

func planCertificate(o Options, now time.Time) ([]File, error) {
	var cert, key []byte
	var err error
	switch o.Cert.Mode {
	case CertFiles:
		cert, key, err = LoadKeyPair(o.Cert.CertFile, o.Cert.KeyFile, o.Hostname, now)
	case CertSelfSigned:
		_, _, invalid := LoadKeyPair(filepath.Join(o.DataDir, certFile), filepath.Join(o.DataDir, keyFile), o.Hostname, now.Add(renewBefore))
		if invalid == nil && !o.Fresh {
			return nil, nil
		}
		cert, key, err = GenerateSelfSigned(o.Hostname, o.Domain, now)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return certificateFiles(cert, key), nil
}

// WriteFiles creates the data directory and replaces the files in it. It never
// replaces files of a directory that the wizard didn't create.
func WriteFiles(dir string, files []File) error {
	for _, f := range files {
		if f.Path == "" || !filepath.IsLocal(filepath.FromSlash(f.Path)) {
			return fmt.Errorf("invalid path %q", f.Path)
		}
	}
	state, err := InspectDataDir(dir)
	if err != nil {
		return err
	}
	if state == DirForeign {
		for _, f := range files {
			if path := filepath.Join(dir, f.Path); exists(path) {
				return fmt.Errorf("%s exists, but the directory was not created by gostfixwizard", path)
			}
		}
	}

	// Docker would create missing directories as root.
	mounted := []string{"mail", "queue", "db"}
	written := []string{"certs"}
	for _, f := range files {
		written = append(written, filepath.Dir(filepath.FromSlash(f.Path)))
	}
	for _, name := range written {
		if err := checkSubdir(dir, name); err != nil {
			return err
		}
	}
	// Later the user may move the data somewhere else and leave a link.
	if state == DirForeign {
		for _, name := range mounted {
			if err := checkSubdir(dir, name); err != nil {
				return err
			}
		}
	}

	// The mode protects everything below: mail and credentials are readable for
	// the users of the containers, that means for everybody.
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	for _, name := range append(mounted, written...) {
		if err := makeSubdir(dir, name); err != nil {
			return err
		}
	}

	for _, f := range files {
		path := filepath.Join(dir, f.Path)
		if f.Keep && exists(path) {
			continue
		}
		if err := replaceFile(path, f.Data, f.Mode); err != nil {
			return err
		}
	}
	return nil
}

// checkSubdir refuses links: files behind them are neither protected by the
// mode of the data directory nor part of its backup.
func checkSubdir(dir, name string) error {
	if name == "." {
		return nil
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a directory", path)
	}
	return err
}

// makeSubdir leaves existing directories alone, the containers own some of them.
func makeSubdir(dir, name string) error {
	path := filepath.Join(dir, name)
	if exists(path) {
		return nil
	}
	mode := os.FileMode(0755)
	if name == "secrets" || name == "certs" {
		mode = 0700
	}
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode) // regardless of the umask
}

// Tests replace them.
var (
	syncFile   = (*os.File).Sync
	renameFile = os.Rename
)

// replaceFile returns when the new content survives a power loss.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gostfixwizard-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(mode))
	if err == nil {
		err = syncFile(tmp) // or the name may survive a power loss without the content
	}
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = renameFile(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir makes new names in a directory survive a power loss.
func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(syncFile(dir), dir.Close())
}

// exists reports also files that can't be accessed, so they aren't replaced.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
