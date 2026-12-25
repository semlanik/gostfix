package wizard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// hookMark is in every hook that the wizard wrote.
const hookMark = "# Written by gostfixwizard."

func hookDir() string { return filepath.Join(LetsEncryptDir, "renewal-hooks", "deploy") }

// hookPath is different for each data directory: a machine may have several
// installations.
func hookPath(dataDir string) string {
	sum := sha256.Sum256([]byte(dataDir))
	return filepath.Join(hookDir(), "gostfix-"+hex.EncodeToString(sum[:4]))
}

// oldHookPath was the only one in older versions.
func oldHookPath() string { return filepath.Join(hookDir(), "gostfix") }

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func hookData(dataDir string) string { return "data=" + shellQuote(dataDir) }

// RenderHook returns the program that certbot runs after it issued a
// certificate. The key comes first: gostfix only loads a complete pair.
//
// It runs as root. Whoever can replace the data directory or certs/ could make it
// write anywhere, so it only works in the directory that was there when the hook
// was made, and only if nobody else can change that one.
func RenderHook(o Options) []byte {
	lineage := filepath.Join(LetsEncryptDir, "live", o.Cert.Name)
	return []byte("#!/bin/sh\n" + hookMark + ` certbot runs this after a renewal, gostfix loads the copies within a minute.
` + hookData(o.DataDir) + `
lineage=` + shellQuote(lineage) + `
certs=` + shellQuote(realCerts(o.DataDir)) + `
[ "${RENEWED_LINEAGE:-}" = "$lineage" ] || exit 0
set -eu
umask 077
fail() {
    echo "gostfix in $data doesn't get the new certificate: $1. Run gostfixwizard, or remove $0 if there is no gostfix any more." >&2
    exit 1
}
cd -P "$data/certs" 2>/dev/null || fail "certs is missing"
[ "$(pwd -P)" = "$certs" ] || fail "certs is another directory now"
[ "$(stat -c %u .)" = "$(id -u)" ] || fail "certs belongs to somebody else"
[ -z "$(find . -prune -perm /022)" ] || fail "others may write to certs"
key=$(mktemp .privkey.pem.XXXXXX)
cert=$(mktemp .fullchain.pem.XXXXXX)
trap 'rm -f "$key" "$cert"' EXIT
cat "$lineage/privkey.pem" > "$key"
cat "$lineage/fullchain.pem" > "$cert"
chmod 0644 "$cert"
mv -f "$key" privkey.pem
mv -f "$cert" fullchain.pem
`)
}

// realCerts returns the directory of the certificate, which is no link itself.
func realCerts(dataDir string) string {
	if real, err := filepath.EvalSymlinks(dataDir); err == nil {
		dataDir = real
	}
	return filepath.Join(dataDir, "certs")
}

// checkOwner makes sure that nobody else can change where the hook writes to.
// Directories that don't exist yet are made by the user of the wizard. The data
// directory may be a link, the hook knows the real one. A link in it may have been
// made by somebody else while the directory was theirs.
func checkOwner(dataDir string) error {
	certs := filepath.Join(dataDir, "certs")
	for _, path := range []string{dataDir, certs} {
		var link, info unix.Stat_t
		if err := unix.Lstat(path, &link); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return &fs.PathError{Op: "lstat", Path: path, Err: err}
		}
		if path == certs && link.Mode&unix.S_IFMT == unix.S_IFLNK {
			return fmt.Errorf("%s is a link, but certbot copies its certificates there as this user. Replace it by a directory", path)
		}
		if err := unix.Stat(path, &info); err != nil { // also a link to nowhere
			return &fs.PathError{Op: "stat", Path: path, Err: err}
		}
		if int(info.Uid) != os.Getuid() || info.Mode&0022 != 0 {
			return fmt.Errorf("certbot copies its certificates to %s as this user, so nobody else may change this directory. Run: chown %d %s && chmod go-w %s",
				path, os.Getuid(), shellQuote(path), shellQuote(path))
		}
	}
	return nil
}

// HookOf returns the name of the certificate that is copied to the data
// directory, "" if there is no hook for it.
func HookOf(dataDir string) (name string, err error) {
	for _, path := range []string{hookPath(dataDir), oldHookPath()} {
		if name, err = readHook(path, dataDir); name != "" || err != nil {
			return name, err
		}
	}
	return "", nil
}

// readHook returns "" for the hook of another data directory, too.
func readHook(path, dataDir string) (name string, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	if !strings.Contains(string(data), hookMark) || !slices.Contains(lines, hookData(dataDir)) {
		return "", nil
	}
	for _, line := range lines {
		if lineage, ok := strings.CutPrefix(line, "lineage="); ok {
			return filepath.Base(strings.Trim(lineage, "'")), nil
		}
	}
	return "", nil
}

func InstallHook(o Options) error {
	if err := os.MkdirAll(hookDir(), 0755); err != nil {
		return err
	}
	if err := replaceFile(hookPath(o.DataDir), RenderHook(o), 0755); err != nil {
		return err
	}
	return removeHook(oldHookPath(), o.DataDir)
}

// RemoveHook leaves hooks of others alone. Without permission to look there is
// none of this installation, CheckHook reports the other cases before.
func RemoveHook(dataDir string) error {
	return errors.Join(removeHook(hookPath(dataDir), dataDir), removeHook(oldHookPath(), dataDir))
}

func removeHook(path, dataDir string) error {
	name, err := readHook(path, dataDir)
	if errors.Is(err, fs.ErrPermission) || err == nil && name == "" {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// CheckHook finds out before anything is changed whether the hook can be
// installed, or removed if o doesn't use certbot. hooked tells that the present
// installation has a certificate of certbot, so there should be a hook.
func CheckHook(o Options, hooked bool) error {
	dir := hookDir()
	if o.Cert.Mode != CertLetsEncrypt {
		name, err := HookOf(o.DataDir)
		if err == nil && name == "" || errors.Is(err, fs.ErrPermission) && !hooked {
			return nil
		}
		if err != nil {
			return needsRoot(err)
		}
		return hookWritable(dir)
	}
	if err := checkOwner(o.DataDir); err != nil {
		return err
	}
	path := hookPath(o.DataDir)
	data, err := os.ReadFile(path)
	if err == nil && !strings.Contains(string(data), hookMark) {
		return fmt.Errorf("%s wasn't written by gostfixwizard, move it away first", path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return needsRoot(err)
	}
	for !exists(dir) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
	}
	return hookWritable(dir)
}

func hookWritable(dir string) error {
	if err := unix.Access(dir, unix.W_OK); err != nil {
		return needsRoot(&fs.PathError{Op: "change", Path: dir, Err: err})
	}
	return nil
}

func needsRoot(err error) error {
	return fmt.Errorf("the hook of certbot belongs to root (%w), run gostfixwizard as root, for example with sudo", err)
}
