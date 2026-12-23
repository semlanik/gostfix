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
	imageID    string       // of the installed image, "" if it is gone
	build      wizard.Build // of the installed image
	source     wizard.Build
	files      wizard.Selection
	action     wizard.Action
	backup     string
	done       bool // the backup exists
	runs       bool // the wizard went back after a failure
}

func askExisting(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, dir, sourceDir string, noStart bool) (wizard.Options, *installation, error) {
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
	if err == nil {
		e.imageID, err = wizard.ImageID(ctx, runner, wizard.ImageLocal)
	}
	if ctx.Err() != nil {
		return wizard.Options{}, nil, wizard.ErrAborted
	}
	if err == nil {
		e.inspection.AddContainers(e.containers, e.imageID != "")
		source, err := sourceBuild(ctx, runner, sourceDir)
		if err != nil {
			return wizard.Options{}, nil, err
		}
		if err := e.installedVersion(ctx, runner, sourceDir, source); err != nil {
			return wizard.Options{}, nil, err
		}
	} else {
		e.inspection.NoContainers(err)
	}
	if err := e.inspection.WriteReport(fio.Out); err != nil {
		return wizard.Options{}, nil, err
	}

	if e.action, err = wizard.AskAction(ctx, fio, e.inspection); err != nil {
		return wizard.Options{}, nil, err
	}
	if noStart && (e.action == wizard.ActionGoBack || e.action == wizard.ActionUpdateMongo || e.action != wizard.ActionKeep && e.action != wizard.ActionClean && !e.inspection.Versions.Same()) {
		return wizard.Options{}, nil, errors.New("another version needs the containers for the backup, the data and the way back, so it can't be installed with -no-start. Nothing was changed")
	}
	o := e.inspection.Options
	if e.action == wizard.ActionClean {
		o = wizard.DefaultOptions()
		o.Fresh = true
	}
	o.DataDir, o.SourceDir = dir, sourceDir
	switch {
	case e.action == wizard.ActionKeep, e.action == wizard.ActionGoBack, e.action == wizard.ActionUpdateMongo:
	case (e.action == wizard.ActionRestore || e.action == wizard.ActionUpdate) && e.inspection.StateOK:
		err = wizard.AskMissing(ctx, fio, &o, e.inspection.Ask)
	default:
		err = wizard.AskOptions(ctx, fio, &o)
	}
	return o, e, err
}

// describe tells what happens to the existing installation.
func (e *installation) describe(o wizard.Options) string {
	text := e.describeUpdate() + "The mail server will be stopped and its data is copied to " + e.backup + " first. This may take a while."
	if e.action == wizard.ActionClean {
		text = "The mail server will be stopped and the existing installation is moved to " + e.backup + "."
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
			err = wizard.CopyData(ctx, runner, out, wizard.CopyImage(e.imageID != ""), dir, e.backup)
		}
	}
	if err == nil {
		e.done = true
		return nil
	}

	return startAgain(ctx, runner, out, e.containers, fmt.Errorf("the backup failed, nothing was changed: %w", err))
}

// startAgain starts the containers that ran before err.
func startAgain(ctx context.Context, runner wizard.Runner, out io.Writer, containers []wizard.Container, err error) error {
	again, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if startErr := wizard.StartContainers(again, runner, out, containers); startErr != nil {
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
	if err != nil && !e.runs {
		text = "The mail server was stopped and may not run now, run gostfixwizard again to start it or to go back.\n" + text
	}
	if err == nil {
		text = e.manualChanges() + text
	}
	if err == nil || errors.Is(err, wizard.ErrAborted) {
		fmt.Fprintf(out, "\n%s\n", text)
		return err
	}
	return fmt.Errorf("%w\n%s", err, text)
}
