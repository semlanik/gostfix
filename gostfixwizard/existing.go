package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"gostfix/wizard"
)

// installation was found in the data directory.
type installation struct {
	inspection wizard.Inspection
	containers []wizard.Container
	hasImage   bool
	action     wizard.Action
	backup     string
	done       bool // the backup exists
}

func askExisting(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, dir, sourceDir string) (wizard.Options, *installation, error) {
	// Renaming a link would leave the data where it is.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return wizard.Options{}, nil, err
	}
	fmt.Fprintf(fio.Out, "\nFound an existing installation in %s, checking it...\n\n", dir)
	e := &installation{}
	if e.inspection, err = wizard.Inspect(dir, time.Now()); err != nil {
		return wizard.Options{}, nil, err
	}
	err = wizard.CheckDocker(ctx, runner)
	if err == nil {
		e.containers, err = wizard.ListContainers(ctx, runner, dir)
	}
	if ctx.Err() != nil {
		return wizard.Options{}, nil, wizard.ErrAborted
	}
	if err == nil {
		e.hasImage = wizard.ImageExists(ctx, runner, wizard.CopyImage(true))
		e.inspection.AddContainers(e.containers, e.hasImage)
	} else {
		e.inspection.NoContainers(err)
	}
	fmt.Fprintln(fio.Out, e.inspection.Report())

	if e.action, err = wizard.AskAction(ctx, fio, e.inspection); err != nil {
		return wizard.Options{}, nil, err
	}
	o := e.inspection.Options
	if e.action == wizard.ActionClean {
		o = wizard.DefaultOptions()
		o.Fresh = true
	}
	o.DataDir, o.SourceDir = dir, sourceDir
	switch {
	case e.action == wizard.ActionKeep:
	case e.action == wizard.ActionRestore && e.inspection.StateOK:
		err = wizard.AskMissing(ctx, fio, &o, e.inspection.Ask)
	default:
		err = wizard.AskOptions(ctx, fio, &o)
	}
	return o, e, err
}

// describe tells what happens to the existing installation.
func (e *installation) describe(o wizard.Options) string {
	text := "The mail server is stopped and its data is copied to " + e.backup + " first. This may take a while."
	if e.action == wizard.ActionClean {
		text = "The mail server is stopped and the existing installation is moved to " + e.backup + "."
	}
	if o.Mongo.Mode == wizard.MongoExternal || e.inspection.Options.Mongo.Mode == wizard.MongoExternal {
		text += "\nThe external MongoDB server is neither backed up nor cleaned, its data stays as it is."
	}
	return text
}

// backUp stops the containers and makes the backup. If that fails, everything is
// as before.
func (e *installation) backUp(ctx context.Context, runner wizard.Runner, out io.Writer, dir string) error {
	fmt.Fprintln(out, "==> Back up the existing installation")
	err := wizard.StopContainers(ctx, runner, out, dir, e.containers)
	if err == nil {
		if e.action == wizard.ActionClean {
			err = wizard.MoveData(dir, e.backup)
		} else {
			err = wizard.CopyData(ctx, runner, out, wizard.CopyImage(e.hasImage), dir, e.backup)
		}
	}
	if err == nil {
		e.done = true
		return nil
	}

	err = fmt.Errorf("the backup failed, nothing was changed: %w", err)
	again, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if startErr := wizard.StartContainers(again, runner, out, e.containers); startErr != nil {
		err = errors.Join(err, fmt.Errorf("the mail server is stopped, it can't be started again: %w", startErr))
	}
	if ctx.Err() != nil {
		fmt.Fprintln(out, err)
		return wizard.ErrAborted
	}
	return err
}

// addBackup makes sure that the end of the wizard names the backup, and tells
// that the server doesn't run if the wizard didn't finish.
func (e *installation) addBackup(out io.Writer, err error) error {
	if !e.done {
		return err
	}
	text := "The backup of the previous installation is in " + e.backup
	if err != nil {
		text = "The mail server was stopped and may not run now, run gostfixwizard again to start it.\n" + text
	}
	if err == nil || errors.Is(err, wizard.ErrAborted) {
		fmt.Fprintf(out, "\n%s\n", text)
		return err
	}
	return fmt.Errorf("%w\n%s", err, text)
}
