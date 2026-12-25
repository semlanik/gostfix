package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gostfix/wizard"
)

// mongoSteps is more than any way from one MongoDB to another has.
const mongoSteps = 5

// updateMongo updates only the MongoDB container, or finishes that.
func (e *installation) updateMongo(ctx context.Context, fio wizard.FormIO, runner wizard.Runner) (err error) {
	o, out := e.inspection.Options, fio.Out
	from, _ := e.inspection.CanUpdateMongo()
	unchanged := func(err error) error {
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	compose, err := wizard.DetectCompose(ctx, runner)
	if err == nil {
		err = wizard.NoteUnknown(out, wizard.CheckComposeImage(ctx, runner, compose, o.DataDir))
	}
	if err == nil {
		err = wizard.NoteUnknown(out, wizard.CheckMongoImage(ctx, runner, compose, o.DataDir))
	}
	if err != nil {
		return unchanged(err)
	}

	finish := o.MongoUpdate != nil
	if finish {
		e.backup = o.Attempt.Backup
		if err := confirmed(wizard.Confirm(ctx, fio, "Finish the update of MongoDB?",
			"The mail server will be stopped until the update is finished. The data is checked again before it is changed.\n"+e.mongoWayBack())); err != nil {
			return err
		}
		e.done = true
	} else {
		path, err := e.mongoPath(ctx, runner, compose)
		if err != nil {
			return unchanged(err)
		}
		e.backup = wizard.FreeBackupDir(o.DataDir, time.Now())
		if err := confirmed(wizard.Confirm(ctx, fio, "Update MongoDB?", fmt.Sprintf(
			"MongoDB is updated: %s\nThe images are downloaded first. Then the mail server will be stopped, and its data is copied to %s. This may take a while.\n%s",
			strings.Join(append([]string{from}, path...), " -> "), e.backup, e.mongoWayBack()))); err != nil {
			return err
		}
		for _, tag := range path {
			if err := wizard.PullMongo(ctx, runner, tag, out); err != nil {
				return unchanged(err)
			}
		}
		if err := e.backUp(ctx, runner, out, o.DataDir); err != nil {
			return err
		}
	}
	defer func() { err = e.addBackup(out, err) }()

	if finish {
		err = wizard.StopContainers(ctx, runner, out, o.DataDir, e.containers)
	} else {
		r := e.recovery()
		r.AllData, r.Mongo = true, from
		o.BeginAttempt(r)
		o.MongoUpdate = &wizard.MongoUpdate{}
		o.MarkUsed()
		err = wizard.SaveState(o.DataDir, o)
	}
	if err == nil {
		err = e.replaceMongo(ctx, runner, compose, &o, out)
	}
	if err != nil {
		return e.failed(ctx, fio, runner, compose, o, e.imageID, err)
	}
	fmt.Fprintf(out, "\nThe mail server is running with the new MongoDB.\n")
	return nil
}

// mongoPath returns the image tags on the way. It depends on the server that
// runs: the image of a tag like 8 changes.
func (e *installation) mongoPath(ctx context.Context, runner wizard.Runner, command []string) ([]string, error) {
	status, err := wizard.ReadMongo(ctx, runner, command, e.inspection.Options)
	if err != nil {
		return nil, err
	}
	path, err := wizard.MongoPath(status.Series())
	if err == nil && len(path) == 0 {
		err = fmt.Errorf("MongoDB %s runs already, but %s has another version", status.Version, wizard.ComposeFile)
	}
	if err != nil {
		return nil, err
	}
	// Whether the file can be changed has to be known before anything is stopped.
	compose, err := os.ReadFile(filepath.Join(e.inspection.Options.DataDir, wizard.ComposeFile))
	for _, tag := range path {
		if err == nil {
			compose, err = wizard.SetMongoTag(compose, tag)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("the MongoDB version in %s can't be changed: %w", wizard.ComposeFile, err)
	}
	return path, nil
}

func (e *installation) mongoWayBack() string {
	dir := e.inspection.Options.DataDir
	text := "Going back later restores mail and database of the backup together: mail and changes since then will only be in the data that is set aside."
	if mountPoint(dir) {
		text += fmt.Sprintf("\n%s is a mount point or contains one, so the wizard can't replace it as a whole. You have to go back by hand if you need to.", dir)
	}
	return text
}

// replaceMongo starts one version after the other. The recovery point is saved
// already. An interrupted run continues with the version in compose.yaml.
func (e *installation) replaceMongo(ctx context.Context, runner wizard.Runner, compose []string, o *wizard.Options, out io.Writer) error {
	if err := protect(ctx, runner, o.Previous, wizard.ImagePrevious); err != nil {
		return err
	}
	if err := protect(ctx, runner, o.Attempt, wizard.ImageAttempt); err != nil {
		return err
	}
	if !o.MongoUpdate.Done {
		if err := stepMongo(ctx, runner, compose, o, out); err != nil {
			return err
		}
		// From here gostfix may change the data, so it isn't compared any more.
		o.MongoUpdate = &wizard.MongoUpdate{Counts: o.MongoUpdate.Counts, Done: true}
		if err := wizard.SaveState(o.DataDir, *o); err != nil {
			return err
		}
	}
	if err := wizard.Restart(ctx, runner, compose, *o, out); err != nil {
		return err
	}
	if err := wizard.NoteUnknown(out, wizard.VerifyRunning(ctx, runner, o.DataDir, e.imageID)); err != nil {
		return err
	}
	return finishAttempt(ctx, runner, o, *o, e.build, e.imageID, out)
}

func stepMongo(ctx context.Context, runner wizard.Runner, compose []string, o *wizard.Options, out io.Writer) error {
	for range mongoSteps {
		if err := wizard.StartMongo(ctx, runner, compose, *o, out); err != nil {
			return err
		}
		status, err := wizard.ReadMongo(ctx, runner, compose, *o)
		if err != nil {
			return err
		}
		if o.MongoUpdate.Counts == nil { // still the installed version
			o.MongoUpdate = &wizard.MongoUpdate{Counts: status.Counts}
			if err := wizard.SaveState(o.DataDir, *o); err != nil {
				return err
			}
		} else if err := compareMongo(*o, status); err != nil {
			return err
		}
		if err := wizard.CheckData(ctx, runner, compose, *o, 0, out); err != nil {
			return err
		}
		// The next version needs it, and this one can't be left any more then.
		series := status.Series()
		if status.FCV != series {
			if err := wizard.RaiseMongo(ctx, runner, compose, *o, series, out); err != nil {
				return err
			}
			if status, err = wizard.ReadMongo(ctx, runner, compose, *o); err != nil {
				return err
			}
			if status.FCV != series {
				return fmt.Errorf("the compatibility version of the database is %s instead of %s", status.FCV, series)
			}
		}
		path, err := wizard.MongoPath(series)
		if err != nil || len(path) == 0 {
			return err
		}
		if err := wizard.StopMongo(ctx, runner, compose, *o, out); err != nil {
			return err
		}
		if err := writeMongoTag(o, path); err != nil {
			return err
		}
	}
	return errors.New("the images of MongoDB don't have the versions of their tags")
}

// compareMongo makes sure that the new version runs and lost nothing.
func compareMongo(o wizard.Options, status wizard.MongoStatus) error {
	data, err := os.ReadFile(filepath.Join(o.DataDir, wizard.ComposeFile))
	if err != nil {
		return err
	}
	if tag := wizard.MongoTag(data); !wizard.RunsTag(tag, status.Version) {
		return fmt.Errorf("MongoDB %s runs instead of %s", status.Version, tag)
	}
	var lost []error
	for _, name := range slices.Sorted(maps.Keys(o.MongoUpdate.Counts)) {
		want := o.MongoUpdate.Counts[name]
		if got, ok := status.Counts[name]; !ok {
			lost = append(lost, fmt.Errorf("the collection %s of the database is missing", name))
		} else if got < want {
			lost = append(lost, fmt.Errorf("the collection %s of the database has %d documents instead of %d", name, got, want))
		}
	}
	return errors.Join(lost...)
}

// writeMongoTag writes the next version to compose.yaml before it is started.
func writeMongoTag(o *wizard.Options, path []string) error {
	name := filepath.Join(o.DataDir, wizard.ComposeFile)
	old, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	data, err := wizard.SetMongoTag(old, path[0])
	if err != nil {
		return err
	}
	files := []wizard.File{{Path: wizard.ComposeFile, Data: data, Mode: 0644}}
	// A file that was changed by hand stays one. The state is saved first, so
	// after an interruption the new hash may be there already.
	recorded := o.Generated[wizard.ComposeFile]
	if recorded == wizard.Hash(old) || recorded == wizard.Hash(data) {
		o.Generated = wizard.Recorded(o.Generated, files)
	}
	o.MongoTag = path[0]
	if len(path) == 1 {
		o.MongoTag = "" // the one of this version
	}
	if err := wizard.SaveState(o.DataDir, *o); err != nil {
		return err
	}
	return writeFiles(o.DataDir, files)
}
