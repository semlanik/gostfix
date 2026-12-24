package wizard

import (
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

func hookPath() string {
	return filepath.Join(LetsEncryptDir, "renewal-hooks", "deploy", "gostfix")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func hookData(dataDir string) string { return "data=" + shellQuote(dataDir) }

// RenderHook returns the program that certbot runs after it issued a
// certificate. The key comes first: gostfix only loads a complete pair.
func RenderHook(o Options) []byte {
	lineage := filepath.Join(LetsEncryptDir, "live", o.Cert.Name)
	return []byte("#!/bin/sh\n" + hookMark + ` certbot runs this after a renewal, gostfix loads the copies within a minute.
` + hookData(o.DataDir) + `
lineage=` + shellQuote(lineage) + `
[ "${RENEWED_LINEAGE:-}" = "$lineage" ] || exit 0
set -eu
umask 077
cd "$data/certs"
install -m 0600 "$lineage/privkey.pem" .privkey.pem.new
install -m 0644 "$lineage/fullchain.pem" .fullchain.pem.new
mv -f .privkey.pem.new privkey.pem
mv -f .fullchain.pem.new fullchain.pem
`)
}

// HookOf returns the name of the certificate that is copied to the data
// directory, "" if there is no hook for it.
func HookOf(dataDir string) (name string, err error) {
	data, err := os.ReadFile(hookPath())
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
	if err := os.MkdirAll(filepath.Dir(hookPath()), 0755); err != nil {
		return err
	}
	return replaceFile(hookPath(), RenderHook(o), 0755)
}

// RemoveHook leaves hooks of others alone. Without permission to look there is
// none of this installation, CheckHook reports the other cases before.
func RemoveHook(dataDir string) error {
	name, err := HookOf(dataDir)
	if errors.Is(err, fs.ErrPermission) || err == nil && name == "" {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Remove(hookPath())
}

// CheckHook finds out before anything is changed whether the hook can be
// installed, or removed if o doesn't use certbot. hooked tells that the present
// installation has a certificate of certbot, so there should be a hook.
func CheckHook(o Options, hooked bool) error {
	dir := filepath.Dir(hookPath())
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
	data, err := os.ReadFile(hookPath())
	if err == nil && !strings.Contains(string(data), hookMark) {
		return fmt.Errorf("%s wasn't written by gostfixwizard, move it away first", hookPath())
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
