package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"gostfix/wizard"
)

// checkCertbot finds out before anything is changed whether the certificate can
// be obtained and renewed.
func checkCertbot(ctx context.Context, runner wizard.Runner, o wizard.Options, old *installation) error {
	if o.Cert.Mode == wizard.CertLetsEncrypt {
		if err := wizard.CheckCertbot(ctx, runner); err != nil {
			return err
		}
	}
	return wizard.CheckHook(o, old != nil && old.inspection.Options.Cert.Name != "")
}

// obtain adds the certificate of Let's Encrypt to files. The mail server runs
// meanwhile, but the certbot container of older versions has to free port 80.
func obtain(ctx context.Context, runner wizard.Runner, out io.Writer, o *wizard.Options, files []wizard.File, containers []wizard.Container) ([]wizard.File, error) {
	if o.Cert.Mode != wizard.CertLetsEncrypt {
		return files, nil
	}
	now := time.Now()
	old := slices.DeleteFunc(slices.Clone(containers), func(c wizard.Container) bool { return c.Service != "certbot" || !c.Running })
	if name, err := wizard.FindCertificate(*o, now); err != nil || name != "" || o.Cert.Webroot != "" {
		old = nil
	}
	if len(old) > 0 {
		args := []string{"stop"}
		for _, c := range old {
			args = append(args, c.ID)
		}
		if err := runner.Run(ctx, nil, out, "docker", args...); err != nil {
			return nil, startAgain(ctx, runner, out, old, fmt.Errorf("stop the certbot container: %w", err))
		}
	}
	certificate, err := wizard.ObtainCertificate(ctx, runner, o, now, out)
	if err == nil {
		files, err = wizard.WithCertificate(files, certificate, *o)
	}
	if err != nil && len(old) > 0 {
		err = startAgain(ctx, runner, out, old, err)
	}
	return files, err
}

// setHook makes certbot give renewed certificates to gostfix, or no longer.
func setHook(o wizard.Options) error {
	if o.Cert.Mode == wizard.CertLetsEncrypt {
		return wizard.InstallHook(o)
	}
	return wizard.RemoveHook(o.DataDir)
}

// certificateOf returns the options of a backup that decide about the hook. An
// installation without the certbot of this machine had no hook.
func certificateOf(r wizard.Recovery, dir string) wizard.Options {
	o := r.BackupState()
	o.DataDir = dir
	if r.HandWritten() || o.Cert.Name == "" {
		o.Cert = wizard.CertOptions{Mode: wizard.CertSelfSigned}
	}
	return o
}

// restoreCertificate also replaces the certificate of the backup, which may have
// expired. The server is more important than the renewal, so problems are only told.
func restoreCertificate(o wizard.Options, out io.Writer) {
	err := setHook(o)
	if o.Cert.Mode == wizard.CertLetsEncrypt {
		files, certErr := wizard.CertificateFiles(o, time.Now())
		if certErr == nil {
			certErr = writeFiles(o.DataDir, files)
		}
		err = errors.Join(err, certErr)
	}
	if err != nil {
		fmt.Fprintf(out, "Note: the certificate is the one of the backup, or its renewal isn't set up: %v\n", err)
	}
}

// notes are shown at the end.
func notes(ctx context.Context, runner wizard.Runner, out io.Writer, o wizard.Options) {
	if o.Cert.Mode == wizard.CertLetsEncrypt {
		if note := wizard.RenewalNote(ctx, runner); note != "" {
			fmt.Fprintf(out, "\n%s\n", note)
		}
	}
	if old := filepath.Join(o.DataDir, "letsencrypt"); isDir(old) {
		fmt.Fprintf(out, "\n%s belongs to the certbot container of older versions. It is only needed to go back to them, you can delete it afterwards.\n", old)
	}
	if example := wizard.NginxExample(o); example != "" {
		fmt.Fprintf(out, "\nThe web server has to pass the web interface on. Example for nginx, the wizard doesn't change its configuration:\n\n%s\n", example)
	}
}
