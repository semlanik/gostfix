package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gostfix/wizard"
)

var mountPoint = wizard.MountPoint // tests replace it

// installedVersion tells what is installed and where it can go back to.
func (e *installation) installedVersion(ctx context.Context, runner wizard.Runner, sourceDir string, source wizard.Build) error {
	o := e.inspection.Options
	note := ""
	if e.imageID != "" {
		e.build, note = wizard.InstalledBuild(ctx, runner, e.image())
	} else if o.Installed != nil {
		e.build = *o.Installed
	}
	if ctx.Err() != nil {
		return wizard.ErrAborted
	}
	installed := e.build
	if o.Installed != nil && o.Installed.DataFormat() > installed.DataFormat() {
		installed.Format = o.Installed.Format // the data is newer than the image
	}
	e.source = source
	e.inspection.AddVersions(wizard.Versions{Checked: true, Installed: installed, Source: source, Back: o.Recovery(ctx, runner),
		Distance: wizard.CommitDistance(ctx, runner, sourceDir, installed, source)})
	if note != "" {
		e.inspection.Note(note)
	}
	if o.Connected && o.Attempt == nil && e.usesDatabase(ctx, runner) {
		e.inspection.Options.Connected = false
	}
	if note := e.otherServer(ctx, runner); note != "" {
		e.inspection.Note(note)
	}
	return nil
}

// usesDatabase tells if the installed gostfix serves, so somebody started it by hand.
// It refuses a database of another format, so that isn't unknown anymore.
func (e *installation) usesDatabase(ctx context.Context, runner wizard.Runner) bool {
	dir := e.inspection.Options.DataDir
	id, err := wizard.RunningImage(ctx, runner, dir)
	return err == nil && id == e.imageID && wizard.Serves(ctx, runner, dir)
}

// otherServer tells if another image than the installed one runs.
func (e *installation) otherServer(ctx context.Context, runner wizard.Runner) string {
	id, err := wizard.RunningImage(ctx, runner, e.inspection.Options.DataDir)
	if err != nil || e.imageID == "" || id == e.imageID {
		return ""
	}
	running, _ := wizard.InstalledBuild(ctx, runner, id)
	return fmt.Sprintf("the server that runs isn't the installed image: it is gostfix %s, %s. %s", running, id, wizard.OtherImageReasons)
}

// needsMigration also finds data that an unfinished update didn't convert: the
// image is the new one already then.
func (e *installation) needsMigration() bool {
	o := e.inspection.Options
	format := e.build.DataFormat()
	if o.Installed != nil {
		format = min(format, o.Installed.DataFormat())
	} else if e.inspection.Adoption != nil && e.imageID != "" {
		// The image tells it.
	} else if !e.inspection.StateOK {
		format = 1 // whether the data was converted is lost, converting it again is harmless
	}
	if o.Attempt != nil {
		format = min(format, o.Attempt.Build.DataFormat())
	}
	return format < e.source.DataFormat()
}

// selectFiles decides which files are written, and remembers their hashes in o.
func (e *installation) selectFiles(o *wizard.Options, files []wizard.File) []wizard.File {
	i := e.inspection
	if e.action == wizard.ActionRestore && i.StateOK && i.Options.Attempt == nil {
		// The state is written separately.
		e.files.Files = slices.DeleteFunc(i.Repair(files), func(f wizard.File) bool { return f.Path == wizard.StateFile })
	} else {
		e.files = i.Select(files)
	}
	o.Generated = wizard.Recorded(wizard.Recorded(i.Options.Generated, i.Matching(files)), e.files.Files)
	for path, hash := range e.files.Rendered {
		o.Generated[path] = hash
	}
	if e.action == wizard.ActionTakeOver {
		// First, so that an interrupted run can be repeated: until compose.yaml is
		// replaced this is still a hand-written installation.
		e.files.Files = append(i.Adoption.OverrideFile(), e.files.Files...)
	}
	return e.files.Files
}

// describeUpdate is shown before the confirmation.
func (e *installation) describeUpdate() string {
	var b strings.Builder
	v := e.inspection.Versions
	if !v.Same() {
		switch {
		case v.Downgrade():
			fmt.Fprintf(&b, "gostfix is replaced by an OLDER version, from %s to %s.\n", v.Installed, v.Source)
		case v.Diverged():
			fmt.Fprintf(&b, "gostfix is replaced, from %s to %s. This source lacks %s of the installed one.\n", v.Installed, v.Source, wizard.Commits(v.Distance.Missing))
		case v.Undecided():
			fmt.Fprintf(&b, "gostfix is replaced, from %s to %s. It isn't known which one is newer.\n", v.Installed, v.Source)
		default:
			fmt.Fprintf(&b, "gostfix is updated from %s to %s.\n", v.Installed, v.Source)
		}
	}
	if e.imageID == "" {
		b.WriteString("The image of the installed gostfix is gone, so the wizard can't go back to the old program. Only the backup is made.\n")
	}
	if dir := e.inspection.Options.DataDir; mountPoint(dir) {
		fmt.Fprintf(&b, "%s is a mount point or contains one, so the wizard can't replace it as a whole. If going back needs the mail and database of the backup, because the data was converted or belongs to another database, you have to do that by hand.\n", dir)
	}
	names := []string{}
	for _, f := range e.files.Files {
		names = append(names, f.Path)
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "Files that are written: %s\n", strings.Join(names, ", "))
	}
	b.WriteString(e.manualChanges())
	return b.String()
}

// manualChanges tells what happens to files that were changed by hand.
func (e *installation) manualChanges() string {
	var b strings.Builder
	if len(e.files.Kept) > 0 {
		fmt.Fprintf(&b, "Changed by hand, they stay as they are: %s\n", strings.Join(e.files.Kept, ", "))
	}
	if len(e.files.New) > 0 {
		fmt.Fprintf(&b, "This version has other content for some of them, compare it with yours: %s\n", strings.Join(e.files.New, ", "))
	}
	if len(e.files.Lost) > 0 {
		fmt.Fprintf(&b, "Changed by hand or by another version, but they don't work with this version or these settings. They are replaced, your content is only in the backup: %s\n", strings.Join(e.files.Lost, ", "))
	}
	return b.String()
}

// confirmMigration asks for a backup that the wizard can't make. Nothing may write to
// the database anymore. found is the installation until now, or nil.
func confirmMigration(ctx context.Context, fio wizard.FormIO, o wizard.Options, found *wizard.Options) error {
	if !o.Migrate || o.Mongo.Mode != wizard.MongoExternal {
		return nil
	}
	text := fmt.Sprintf("If the database on %s is of an older gostfix, it is converted to the new format: the marks of folder, trash and spam change, the texts of mails don't. "+
		"gostfix can't undo that, and the database is not in the backup of the wizard: going back needs your own backup of it. "+
		"Stop every other gostfix that uses this database, and make the backup now. A new, empty database needs none.", o.Mongo.Host)
	if found != nil && found.Attempt != nil && found.Attempt.NeedsDatabase() && o.SameDatabase(found.Attempt.BackupState()) {
		text += fmt.Sprintf("\nAn earlier update with this database didn't finish, so it may be converted in part. Don't overwrite a backup of %s: going back to %s needs the database of that time.", stoppedAt(*found.Attempt), found.Attempt.Name())
	} else if found != nil && found.Connected && o.SameDatabase(*found) {
		text += "\nAn earlier run with this database didn't finish, so it may be converted in part. Don't overwrite a backup that you made before that run: only an unconverted database can be used with an older gostfix."
	}
	return confirmed(wizard.Confirm(ctx, fio, "I backed up this database, continue?", text))
}

func confirmed(ok bool, err error) error {
	if err == nil && !ok {
		err = wizard.ErrAborted
	}
	return err
}

// deploy is the only way to replace files or image of an existing installation.
// Until the backup is complete it changes nothing, and from then on there is a
// way back.
func (e *installation) deploy(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, compose []string, o *wizard.Options, files []wizard.File) error {
	out := fio.Out
	var err error
	if e.action == wizard.ActionTakeOver {
		err = wizard.CheckComposeFiles(ctx, runner, compose, o.DataDir, files)
	} else if !e.inspection.Broken(wizard.ComposeFile) { // else it is replaced, so its image doesn't count
		err = wizard.NoteUnknown(out, wizard.CheckComposeImage(ctx, runner, compose, o.DataDir))
	}
	newID := ""
	if err == nil {
		newID, err = buildNew(ctx, runner, *o, e.source, out)
	}
	if err != nil {
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if files, err = obtain(ctx, runner, out, o, files, e.containers); err != nil {
		discard(ctx, runner, wizard.ImageNew)
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if err := e.backUp(ctx, fio, runner, *o); err != nil {
		discard(ctx, runner, wizard.ImageNew)
		return err
	}

	if err := e.replace(ctx, runner, compose, o, files, newID, out); err != nil {
		discard(ctx, runner, wizard.ImageNew)
		return e.failed(ctx, fio, runner, compose, *o, newID, err)
	}
	return nil
}

// replace installs what was built. o always has the recovery point afterwards.
func (e *installation) replace(ctx context.Context, runner wizard.Runner, compose []string, o *wizard.Options, files []wizard.File, newID string, out io.Writer) error {
	found := e.inspection.Options
	if e.action == wizard.ActionTakeOver {
		found = *o // what was found isn't complete, nothing can be installed with it
	}
	found.BeginAttempt(e.recovery())
	o.Attempt, o.Previous, o.Restoring = found.Attempt, found.Previous, found.Restoring
	if err := wizard.SaveState(o.DataDir, found); err != nil {
		return err
	}
	// An earlier run may have been interrupted before it tagged them. Previous is
	// first, because the tag of the attempt may be the only one of its image.
	if err := protect(ctx, runner, o.Previous, wizard.ImagePrevious); err != nil {
		return err
	}
	if err := protect(ctx, runner, o.Attempt, wizard.ImageAttempt); err != nil {
		return err
	}
	if err := wizard.TagImage(ctx, runner, newID, wizard.ImageLocal); err != nil {
		return err
	}
	discard(ctx, runner, wizard.ImageNew)

	if e.action == wizard.ActionTakeOver {
		if err := wizard.RemoveProject(ctx, runner, out, compose, o.DataDir, e.inspection.Adoption.Project); err != nil {
			return err
		}
	}
	if err := writeFiles(o.DataDir, files); err != nil {
		return err
	}
	if err := setHook(*o); err != nil {
		return err
	}
	// The state has to fit to the files, whatever happens next.
	if err := wizard.SaveState(o.DataDir, *o); err != nil {
		return err
	}
	// Before MarkUsed: no gostfix has worked on the data yet.
	if err := wizard.NoteUnknown(out, wizard.CheckComposeImage(ctx, runner, compose, o.DataDir)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil { // NoteUnknown doesn't return it
		return err
	}
	o.MarkUsed()
	if err := wizard.SaveState(o.DataDir, *o); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nThe configuration is in %s\n", o.DataDir)
	if err := wizard.Start(ctx, runner, compose, *o, out); err != nil {
		return err
	}
	if err := wizard.NoteUnknown(out, wizard.VerifyRunning(ctx, runner, o.DataDir, newID)); err != nil {
		return err
	}

	done := *o
	done.MarkUserCreated()
	return finishAttempt(ctx, runner, o, done, e.source, newID, out)
}

// finishAttempt saves that the installation works, with the state done.
func finishAttempt(ctx context.Context, runner wizard.Runner, o *wizard.Options, done wizard.Options, build wizard.Build, imageID string, out io.Writer) error {
	replaced := done.FinishAttempt(build, imageID)
	if err := wizard.SaveState(o.DataDir, done); err != nil {
		return err
	}
	*o = done
	if replaced {
		if err := wizard.TagImage(ctx, runner, o.Previous.ImageID, wizard.ImagePrevious); err != nil {
			// The other tag still protects the image.
			fmt.Fprintln(out, err)
			return nil
		}
	}
	discard(ctx, runner, wizard.ImageAttempt)
	discard(ctx, runner, wizard.ImageCheck)
	return nil
}

// protect tags the image of a recovery point if it still exists. Docker may
// delete an image without a tag.
func protect(ctx context.Context, runner wizard.Runner, r *wizard.Recovery, tag string) error {
	if r == nil || r.ImageID == "" {
		return nil
	}
	id, err := wizard.ImageID(ctx, runner, r.ImageID)
	if err != nil || id == "" {
		return err
	}
	return wizard.TagImage(ctx, runner, id, tag)
}

// discard removes a tag that may not exist. A tag that stays does no harm.
func discard(ctx context.Context, runner wizard.Runner, tag string) {
	wizard.DiscardImage(ctx, runner, tag)
}

// failed offers to go back after the installation was changed. The result is
// never nil.
func (e *installation) failed(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, compose []string, o wizard.Options, newID string, reason error) error {
	if ctx.Err() != nil {
		return wizard.ErrAborted
	}
	recovery := o.Attempt
	if recovery == nil || o.Recovery(ctx, runner) != recovery {
		return fmt.Errorf("%w\nThe wizard can't go back to the old program, because its image or its backup is gone", reason)
	}
	b := &goingBack{recovery: *recovery, attempt: true, present: o, copied: true}
	if err := b.possible(); err != nil {
		return fmt.Errorf("%w\n%w", reason, err)
	}
	fmt.Fprintf(fio.Out, "\nIt failed: %v\n", reason)
	title, runs := "Go back to "+recovery.Name()+"?", recovery.Name()
	if recovery.ImageID == newID && recovery.Mongo == "" {
		title, runs = "Go back to the settings before?", "the installation before"
	}
	err := b.confirm(ctx, fio, title, true)
	if err != nil {
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return reason // no, or there are no more answers
	}
	err = b.run(ctx, fio, runner, compose)
	e.touched = b.touched
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, wizard.ErrAborted) {
			return reason // the database isn't restored
		}
		return fmt.Errorf("%w\nGoing back failed too: %w", reason, err)
	}
	e.runs = true
	return fmt.Errorf("%w\nThe wizard went back: %s", reason, b.result(runs))
}

// goingBack replaces the present installation with an earlier one.
type goingBack struct {
	recovery wizard.Recovery
	attempt  bool           // it is Options.Attempt, not Previous
	present  wizard.Options // state of the present installation
	copied   bool           // the present data is in a backup already
	touched  bool           // the user restores the external database, or has done it
	saved    string         // where the present data goes
	warning  string         // for the confirmation
	other    bool           // another image than the one of recovery runs afterwards
}

// result tells what runs after going back to name.
func (b *goingBack) result(name string) string {
	if b.other {
		return fmt.Sprintf("the configuration of before runs again, but with another image than %s. That may have been so before, too. %s", b.recovery.Name(), wizard.OtherImageReasons)
	}
	return name + " runs again"
}

// possible returns what to do by hand if the wizard can't go back.
func (b *goingBack) possible() error {
	r, dir := b.recovery, b.present.DataDir
	if !r.AllData || !mountPoint(dir) {
		return nil
	}
	database := ""
	if r.NeedsDatabase() {
		database = fmt.Sprintf(" Restore the external database on %s to its state of %s.", r.BackupState().Mongo.Host, stoppedAt(r))
	}
	return fmt.Errorf("the wizard can't go back to %s, because %s is a mount point or contains one and can't be replaced as a whole. By hand: run \"docker compose down\" there, move its content away, and copy the content of %s into it with \"cp -a\" as root. A mounted directory stays in its place, only its content is replaced.%s Then run \"docker tag %s %s\", and \"docker compose up -d --wait\" in %s",
		r.Name(), dir, r.Backup, database, r.ImageID, wizard.ImageLocal, dir)
}

func (b *goingBack) confirm(ctx context.Context, fio wizard.FormIO, title string, def bool) error {
	b.saved = wizard.FreeBackupDir(b.present.DataDir, time.Now())
	r, date := b.recovery, stoppedAt(b.recovery)
	old := r.BackupState()
	var text strings.Builder
	fmt.Fprintf(&text, "The mail server will be stopped, and %s is started again with its settings, passwords and certificates of %s.\n", r.Name(), date)
	if r.AllData {
		fmt.Fprintf(&text, "Mail and database of that time come back too, because they belong together: mail and changes since then will only be in %s\n", b.saved)
	} else {
		text.WriteString("Mail, users and mailboxes stay. Settings that were changed since then go back too.\n")
		if !b.copied {
			fmt.Fprintf(&text, "The present data is copied to %s first.\n", b.saved)
		}
		if old.Mongo.Mode == wizard.MongoExternal && (old.Mongo.User != b.present.Mongo.User || old.Mongo.Password != b.present.Mongo.Password) {
			fmt.Fprintf(&text, "That includes user and password of the external MongoDB server %s.\n", old.Mongo.Host)
		}
	}
	if b.warning != "" {
		fmt.Fprintf(&text, "Warning: %s\n", b.warning)
	}
	if r.NeedsDatabase() {
		fmt.Fprintf(&text, "The external database on %s has to go back to its state of %s, from your own backup. The wizard asks for it once the mail server is stopped, and waits.\n", old.Mongo.Host, stoppedAt(r))
	}
	return confirmed(wizard.ConfirmDefault(ctx, fio, title, text.String(), def))
}

// confirmDatabase is asked when nothing writes to the database anymore. An error
// isn't a "no": the user may be restoring the database right now.
func (b *goingBack) confirmDatabase(ctx context.Context, fio wizard.FormIO) (restored bool, err error) {
	no := "starts the mail server again if it ran before"
	if b.copied { // after a failed update
		no = "leaves the mail server stopped, and you can go back later"
	}
	return wizard.Confirm(ctx, fio, "I restored the database to its state of "+stoppedAt(b.recovery)+" from my own backup", fmt.Sprintf(
		"The mail server is stopped, restore the database now. The external MongoDB server %s was used after that backup. The wizard can't restore it, and its present content doesn't fit to the mail files of the backup. Without it nothing is changed: \"no\" %s, so it is only right if the database is still the one of the present version.", b.recovery.BackupState().Mongo.Host, no))
}

// stoppedAt is the time that a backup of the database has to be of, to fit to the
// files of the backup.
func stoppedAt(r wizard.Recovery) string {
	if r.Stopped.IsZero() { // of an older wizard
		return backupDate(r.Backup)
	}
	return r.Stopped.Local().Format(time.DateTime)
}

var backupTime = regexp.MustCompile(`-(\d{4}-\d\d-\d\d)-(\d\d)(\d\d)(\d\d)-backup$`)

func backupDate(backup string) string {
	match := backupTime.FindStringSubmatch(backup)
	if match == nil {
		return "the backup " + backup
	}
	return match[1] + " " + match[2] + ":" + match[3] + ":" + match[4]
}

// run leaves the containers stopped if it fails after something was changed.
func (b *goingBack) run(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, compose []string) error {
	out := fio.Out
	fmt.Fprintf(out, "==> Go back to %s\n", b.recovery.Name())
	dir := b.present.DataDir
	// A failed start may have left containers that write.
	containers, err := wizard.ListContainers(ctx, runner, dir)
	if err == nil {
		err = wizard.StopContainers(ctx, runner, out, dir, containers)
	}
	if err == nil && b.recovery.AllData {
		err = b.replaceData(ctx, fio, runner)
	} else if err == nil && !b.copied {
		err = wizard.CopyData(ctx, runner, out, b.recovery.ImageID, dir, b.saved)
	}
	const repeat = "The database is restored already, or in part, so nothing else fits to it and the mail server stays stopped. Finish restoring it, then run gostfixwizard and go back again"
	if b.touched && errors.Is(err, wizard.ErrAborted) {
		fmt.Fprintln(out, repeat) // nobody prints the text of ErrAborted
		return wizard.ErrAborted
	}
	if b.touched && err != nil {
		return fmt.Errorf("%w\n%s", err, repeat)
	}
	if err != nil {
		if err != wizard.ErrAborted {
			err = fmt.Errorf("nothing was changed: %w", err)
		}
		if !b.copied { // chosen in the menu, so what ran until now may work
			err = startAgain(ctx, runner, out, containers, err)
		}
		return err
	}

	err = b.removeProject(ctx, runner, compose, out)
	if err == nil {
		err = b.restore(ctx, runner, compose, out)
	}
	if err != nil {
		// Nothing may run on data that is incomplete or doesn't fit.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if containers, listErr := wizard.ListContainers(stop, runner, dir); listErr == nil {
			_ = wizard.StopContainers(stop, runner, out, dir, containers)
		}
		where := "the backup is " + b.recovery.Backup
		if b.recovery.AllData || !b.copied {
			where += ", the data before going back is in " + b.saved
		}
		if b.touched {
			where += ".\n" + repeat
		}
		return fmt.Errorf("%w\nThe mail server is stopped, %s", err, where)
	}
	return nil
}

// removeProject makes room for the networks of a hand-written installation.
func (b *goingBack) removeProject(ctx context.Context, runner wizard.Runner, compose []string, out io.Writer) error {
	if !b.recovery.HandWritten() {
		return nil
	}
	return wizard.RemoveProject(ctx, runner, out, compose, b.present.DataDir, wizard.ProjectName)
}

// states returns the state of the restored installation, and the one until it
// runs: with that the next run of the wizard can repeat going back.
func (b *goingBack) states() (state, unfinished wizard.Options) {
	old := b.recovery.BackupState()
	old.DataDir = b.present.DataDir
	state = b.present.RestoredState(old, b.attempt)
	unfinished = state
	if b.recovery.HandWritten() {
		unfinished = b.present // the answers of the backup aren't complete
		unfinished.Restoring = false
	}
	recovery := b.recovery
	recovery.GoingBack = recovery.Mongo != "" // db/ is of another version then
	unfinished.Attempt = &recovery
	return state, unfinished
}

// replaceData puts a copy of the backup in the place of the present data. The
// state in the backup is out of date, so it is replaced before the copy is used.
// If it fails no file was changed, but the database may be touched.
func (b *goingBack) replaceData(ctx context.Context, fio wizard.FormIO, runner wizard.Runner) error {
	// The copy has the name that the present data gets. It comes before the question
	// for the database, because it takes long and can fail.
	if err := wizard.CopyData(ctx, runner, fio.Out, b.recovery.ImageID, b.recovery.Backup, b.saved); err != nil {
		return err
	}
	onlyCopy := fmt.Sprintf("%s is only a copy of the backup %s, you can delete it", b.saved, b.recovery.Backup)
	_, unfinished := b.states()
	err := wizard.SaveState(b.saved, unfinished)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && b.recovery.NeedsDatabase() {
		// First, because nobody can write it anymore if the machine is turned off.
		if err = setRestoring(b.present.DataDir, true); err == nil {
			restored, err := b.confirmDatabase(ctx, fio)
			if err != nil || !restored {
				fmt.Fprintln(fio.Out, onlyCopy)
				b.touched = err != nil
				if !b.touched {
					if err := setRestoring(b.present.DataDir, false); err != nil {
						return err
					}
				}
				return wizard.ErrAborted
			}
			b.touched = true
		}
	}
	if err == nil {
		err = swapData(b.present.DataDir, b.saved)
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, onlyCopy)
	}
	return nil
}

// setRestoring changes nothing else in the stored state.
func setRestoring(dir string, restoring bool) error {
	o, err := wizard.LoadState(dir)
	if err != nil {
		return err
	}
	o.Restoring = restoring
	return wizard.SaveState(dir, o)
}

func (b *goingBack) restore(ctx context.Context, runner wizard.Runner, compose []string, out io.Writer) error {
	r, dir := b.recovery, b.present.DataDir
	state, unfinished := b.states()
	if !r.AllData {
		if err := wizard.RestoreConfig(r.Backup, dir); err != nil {
			return err
		}
		if err := wizard.SaveState(dir, unfinished); err != nil {
			return err
		}
	}
	restoreCertificate(certificateOf(r, dir), out)

	// Only images with a format have the command.
	checkBefore, checkAfter := false, false
	if r.NeedsDatabase() {
		checkBefore, checkAfter = r.Build.Format == 0, r.Build.Format != 0
	}
	if checkBefore {
		if err := checkerImage(ctx, runner, r.ImageID); err != nil {
			return err
		}
		if err := wizard.CheckData(ctx, runner, compose, state, r.Build.DataFormat(), out); err != nil {
			return err
		}
	}
	if err := wizard.TagImage(ctx, runner, r.ImageID, wizard.ImageLocal); err != nil {
		return err
	}
	if r.Image != "" {
		if err := wizard.TagImage(ctx, runner, r.ImageID, r.Image); err != nil {
			return err
		}
	}
	if checkAfter {
		if err := wizard.CheckData(ctx, runner, compose, state, 0, out); err != nil {
			return err
		}
	}
	if err := wizard.Restart(ctx, runner, compose, state, out); err != nil {
		return err
	}
	// Not a failure: the installation of before may have run another image too.
	b.other = wizard.NoteUnknown(out, wizard.VerifyRunning(ctx, runner, dir, r.ImageID)) != nil
	if !b.other {
		state.Connected = false // it works with the database
	}
	if r.HandWritten() {
		if err := wizard.ForgetState(dir); err != nil {
			return err
		}
	} else if err := wizard.SaveState(dir, state); err != nil {
		return err
	}
	discard(ctx, runner, wizard.ImageAttempt)
	discard(ctx, runner, wizard.ImageCheck)
	if state.Previous == nil {
		discard(ctx, runner, wizard.ImagePrevious)
	}
	return nil
}

// checkerImage makes gostfix:local an image that can check the data. old can't,
// and it is gostfix:local already if going back to it failed before.
func checkerImage(ctx context.Context, runner wizard.Runner, old string) error {
	local, err := wizard.ImageID(ctx, runner, wizard.ImageLocal)
	if err != nil {
		return err
	}
	if local != "" && local != old {
		return wizard.TagImage(ctx, runner, local, wizard.ImageCheck)
	}
	checker, err := wizard.ImageID(ctx, runner, wizard.ImageCheck)
	if err != nil {
		return err
	}
	if checker == "" {
		return fmt.Errorf("the image %s, which checks the format of the database, is gone. Update gostfix first, then go back again", wizard.ImageCheck)
	}
	return wizard.TagImage(ctx, runner, checker, wizard.ImageLocal)
}

// recovery is the way back to the present installation.
func (e *installation) recovery() wizard.Recovery {
	a := e.inspection.Adoption
	r := wizard.Recovery{Build: e.build, ImageID: e.imageID, Backup: e.backup, Stopped: e.stopped, Origin: wizard.OriginWizard}
	if a == nil {
		return r
	}
	r.Origin = wizard.OriginHand
	// A name with a digest can't be given to an image, and always means the same one.
	if !strings.Contains(a.Image, "@") && a.Image != wizard.ImageLocal {
		r.Image = a.Image
	}
	return r
}

// goBack is the choice in the menu.
func (e *installation) goBack(ctx context.Context, fio wizard.FormIO, runner wizard.Runner) error {
	o := e.inspection.Options
	recovery := e.inspection.Versions.Back
	b := &goingBack{recovery: *recovery, attempt: recovery == o.Attempt, present: o}
	if err := b.possible(); err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if err := wizard.CheckHook(certificateOf(*recovery, o.DataDir), o.Cert.Name != ""); err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	compose, err := wizard.DetectCompose(ctx, runner)
	if err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if err := wizard.CheckComposeImage(ctx, runner, compose, o.DataDir); e.inspection.Adoption == nil && errors.Is(err, wizard.ErrOtherImage) {
		b.warning = err.Error()
	}
	if err := b.confirm(ctx, fio, "Go back to "+recovery.Name()+"?", false); err != nil {
		return err
	}
	if err := b.run(ctx, fio, runner, compose); err != nil {
		if ctx.Err() != nil {
			if err != wizard.ErrAborted { // which has no more to tell
				fmt.Fprintln(fio.Out, err)
			}
			return wizard.ErrAborted
		}
		return err
	}
	fmt.Fprintf(fio.Out, "\n%s.\nThe data before going back is in %s\nThe backup %s stays, too.\n", b.result(recovery.Name()), b.saved, filepath.Clean(recovery.Backup))
	return nil
}
