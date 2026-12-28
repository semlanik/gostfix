// gostfixwizard configures and starts gostfix and postfix in a container.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"gostfix/internal/build"
	"gostfix/wizard"
)

func main() {
	ctx, stop := interruptible()
	defer stop()

	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, execRunner{})
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, wizard.ErrAborted):
		fmt.Fprintln(os.Stderr, "Aborted.")
		os.Exit(130)
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// interruptible also ends if the terminal is gone: the mail server may be stopped
// while the wizard waits for an answer, and has to start again.
func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// execRunner runs real commands.
type execRunner struct{}

func (execRunner) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	cmd.Stdout = out
	cmd.Stderr = out
	// Let docker clean up instead of killing it.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	return cmd.Run()
}

// Tests replace them.
var (
	writeFiles  = wizard.WriteFiles
	swapData    = wizard.SwapData
	sourceBuild = wizard.SourceBuild
	checkPorts  = wizard.CheckPorts
)

func run(ctx context.Context, args []string, in io.Reader, out io.Writer, runner wizard.Runner) (err error) {
	flags := flag.NewFlagSet("gostfixwizard", flag.ContinueOnError)
	flags.SetOutput(out)
	source := flags.String("source", "", "gostfix source `directory` the image is built from (default: found automatically)")
	noStart := flags.Bool("no-start", false, "only write the files and print the commands that start the server")
	accessible := flags.Bool("accessible", false, "use plain prompts instead of full screen forms")
	version := flags.Bool("version", false, "print the version of this wizard and exit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if *version {
		return build.WriteVersion(out, "gostfixwizard", false)
	}

	sourceDir, err := findSource(*source)
	if err != nil {
		return err
	}
	if err := wizard.CheckSource(sourceDir); err != nil {
		return err
	}
	fio := wizard.FormIO{In: in, Out: out, Accessible: *accessible}

	o, old, err := ask(ctx, fio, runner, sourceDir, *noStart)
	if err != nil || old != nil && old.action == wizard.ActionKeep {
		return err
	}
	if old != nil && old.action == wizard.ActionGoBack {
		return old.goBack(ctx, fio, runner)
	}
	if old != nil && old.action == wizard.ActionUpdateMongo {
		return old.updateMongo(ctx, fio, runner)
	}
	replaces := old != nil && old.action != wizard.ActionClean
	if replaces {
		o.MarkConnected(&old.inspection.Options)
		o.Migrate = o.Connected || old.needsMigration()
	} else {
		o.MarkConnected(nil)
		o.Migrate = o.Connected
		source, err := sourceBuild(ctx, runner, sourceDir)
		if err != nil {
			return err
		}
		o.Installed = &source
	}
	userGenerated, err := o.FillPasswords()
	if err != nil {
		return err
	}
	if err := o.Validate(); err != nil {
		return fmt.Errorf("the answers can't be used, nothing was written:\n%w", err)
	}
	if err := checkCertbot(ctx, runner, o, old); err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	now := time.Now()
	files, err := wizard.Plan(o, now)
	if err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if !replaces {
		o.Generated = wizard.Recorded(nil, files)
	} else {
		files = old.selectFiles(&o, files)
	}
	description := o.Summary()
	if old != nil {
		old.backup = wizard.FreeBackupDir(o.DataDir, now)
		description += "\n" + old.describe(o)
	}
	ok, err := wizard.Confirm(ctx, fio, "Write the configuration and continue?", description)
	if err != nil {
		return err
	}
	if !ok {
		return wizard.ErrAborted
	}

	if old != nil {
		defer func() { err = old.addBackup(out, err) }()
	}
	if !*noStart {
		if err := checkPorts(o, old.published()); err != nil {
			return fmt.Errorf("%w\nNothing was changed", err)
		}
	}
	if replaces && !*noStart {
		compose, err := wizard.DetectCompose(ctx, runner)
		if err != nil {
			return fmt.Errorf("%w\nNothing was changed", err)
		}
		userCreated := o // the summary of a user that was just created
		if err := old.deploy(ctx, fio, runner, compose, &o, files); err != nil {
			return err
		}
		userCreated.Cert = o.Cert
		summary := userCreated.Summary()
		fmt.Fprintf(out, "\nThe mail server is running.\n\n%s\n", summary)
		finish(ctx, runner, out, compose, o, userGenerated)
		return nil
	}
	var compose []string
	newID := ""
	if !*noStart {
		if old != nil {
			// A clean installation: the old server runs until the new one can start.
			compose, newID, err = prepareClean(ctx, runner, o, files, out)
		} else if o.Cert.Mode == wizard.CertLetsEncrypt {
			// Requests are limited, so none is made for a server that can't be built.
			// Without Docker the files are written, the user starts it later.
			if compose, err = wizard.DetectCompose(ctx, runner); err == nil {
				newID, err = buildNew(ctx, runner, o, *o.Installed, out)
			} else if errors.Is(err, wizard.ErrNoCompose) || errors.Is(err, wizard.ErrNoDaemon) {
				err = nil
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return wizard.ErrAborted
			}
			return fmt.Errorf("%w\nNothing was changed", err)
		}
	}
	files, err = obtain(ctx, runner, out, &o, files, old.running())
	if err != nil {
		if newID != "" {
			discard(ctx, runner, wizard.ImageNew)
		}
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	if old != nil {
		err = old.backUp(ctx, fio, runner, o)
	} else {
		err = confirmMigration(ctx, fio, o, nil)
	}
	if err != nil {
		if newID != "" {
			discard(ctx, runner, wizard.ImageNew)
		}
		return err
	}
	err = writeFiles(o.DataDir, files)
	if err == nil {
		err = setHook(o)
	}
	if err == nil && replaces {
		o.MarkUsed()
		err = wizard.SaveState(o.DataDir, o)
	}
	if err != nil {
		if newID != "" {
			discard(ctx, runner, wizard.ImageNew)
		}
		if old != nil {
			return fmt.Errorf("%w\nThe configuration may be incomplete, so the mail server stays stopped. Run gostfixwizard again, or put the backup back", err)
		}
		return err
	}
	fmt.Fprintf(out, "\nThe configuration is in %s\n", o.DataDir)

	manual := func(compose []string) {
		fmt.Fprintln(out, "\nStart the server with these commands:")
		built := o
		if replaces {
			built.Installed = &old.source // the state has the last one that worked
		}
		for _, command := range wizard.ManualCommands(compose, built) {
			fmt.Fprintln(out, "  "+command)
		}
		if userGenerated {
			fmt.Fprintf(out, "\nGenerated password of %s, enter it when asked: %s\n", o.User.Email, o.User.Password)
		}
		notes(ctx, runner, out, o)
	}

	if newID == "" {
		compose, err = wizard.DetectCompose(ctx, runner)
		if *noStart {
			manual(compose)
			return nil
		}
		if err != nil {
			manual(compose)
			return err
		}
		newID, err = buildNew(ctx, runner, o, *o.Installed, out)
	}
	if err == nil {
		err = wizard.StartNew(ctx, runner, compose, o, newID, out)
	}
	if err != nil {
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nFix the problem and run gostfixwizard again with the same data directory, your answers are kept", err)
	}

	summary := o.Summary() // of the user that was just created
	o.MarkUserCreated()
	o.Connected = false
	if err := wizard.SaveState(o.DataDir, o); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nThe mail server is running.\n\n%s\n", summary)
	finish(ctx, runner, out, compose, o, userGenerated)
	return nil
}

// buildNew builds the image that StartNew or replace installs.
func buildNew(ctx context.Context, runner wizard.Runner, o wizard.Options, want wizard.Build, out io.Writer) (string, error) {
	return wizard.BuildNew(ctx, runner, o, want, func(ctx context.Context) (wizard.Build, error) {
		return sourceBuild(ctx, runner, o.SourceDir)
	}, out)
}

// prepareClean does everything that can fail before the old server is stopped.
func prepareClean(ctx context.Context, runner wizard.Runner, o wizard.Options, files []wizard.File, out io.Writer) (compose []string, newID string, err error) {
	compose, err = wizard.DetectCompose(ctx, runner)
	if err != nil {
		return nil, "", err
	}
	if os.Getenv("COMPOSE_FILE") != "" {
		if err := checkEnvironment(ctx, runner, compose, files, out); err != nil {
			return nil, "", err
		}
	}
	newID, err = buildNew(ctx, runner, o, *o.Installed, out)
	return compose, newID, err
}

// checkEnvironment asks compose in a directory that has only the new
// compose.yaml: an override in the old directory moves away with the data.
func checkEnvironment(ctx context.Context, runner wizard.Runner, compose []string, files []wizard.File, out io.Writer) error {
	dir, err := os.MkdirTemp("", "gostfixwizard")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	i := slices.IndexFunc(files, func(f wizard.File) bool { return f.Path == wizard.ComposeFile })
	if i >= 0 {
		if err := os.WriteFile(filepath.Join(dir, wizard.ComposeFile), files[i].Data, 0600); err != nil {
			return err
		}
	}
	return wizard.NoteUnknown(out, wizard.CheckComposeImage(ctx, runner, compose, dir))
}

// ask returns the answers, and the existing installation if there is one.
func ask(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, sourceDir string, noStart bool) (wizard.Options, *installation, error) {
	def := "/srv/gostfix"
	if home, err := os.UserHomeDir(); err == nil && os.Getuid() != 0 {
		def = filepath.Join(home, "gostfix-data")
	}
	dir, err := wizard.AskDataDir(ctx, fio, def)
	if err != nil {
		return wizard.Options{}, nil, err
	}
	if left, err := wizard.UndoSwap(dir); err != nil {
		return wizard.Options{}, nil, err
	} else if left != "" {
		fmt.Fprintf(fio.Out, "Going back was interrupted. Your data is in %s again, and you can repeat it.\n%s is only a copy of the backup, you can delete it.\n", dir, left)
	}
	state, err := wizard.InspectDataDir(dir)
	if err != nil {
		return wizard.Options{}, nil, err
	}

	o := wizard.DefaultOptions()
	switch state {
	case wizard.DirInstalled:
		return askExisting(ctx, fio, runner, dir, sourceDir, noStart)
	case wizard.DirForeign:
		ok, err := wizard.Confirm(ctx, fio, "Use it anyway?", dir+" is not empty and wasn't created by gostfixwizard. Existing files are never replaced, but only you will have access to the directory.")
		if err != nil {
			return o, nil, err
		}
		if !ok {
			return o, nil, wizard.ErrAborted
		}
	}
	o.DataDir = dir
	o.SourceDir = sourceDir
	return o, nil, wizard.AskOptions(ctx, fio, runner, &o)
}

func finish(ctx context.Context, runner wizard.Runner, out io.Writer, compose []string, o wizard.Options, userGenerated bool) {
	if userGenerated {
		fmt.Fprintf(out, "Generated password of %s: %s\nIt is not stored anywhere, write it down now.\n\n", o.User.Email, o.User.Password)
	}
	if o.Mongo.Mode == wizard.MongoContainer {
		fmt.Fprintf(out, "The MongoDB password is in %s\n", filepath.Join(o.DataDir, "secrets"))
	}
	command := wizard.ShellCommand(append(slices.Clone(compose), "--project-directory", o.DataDir))
	fmt.Fprintf(out, `DNS: %[1]s needs an A record, %[2]s an MX record pointing to %[1]s

Manage the server:
  %[3]s logs -f
  %[3]s run --rm gostfix manage user add NAME@%[2]s
  %[3]s restart gostfix      (needed after every change of users or mailboxes)
`, o.Hostname, o.Domain, command)
	notes(ctx, runner, out, o)
}

// findSource looks for the gostfix checkout: the given directory, or the current
// one and the one of the executable with their parents.
func findSource(given string) (string, error) {
	if given != "" {
		dir, err := filepath.Abs(given)
		if err != nil {
			return "", err
		}
		if !isSource(dir) {
			return "", fmt.Errorf("%s is not a gostfix source directory", dir)
		}
		return dir, nil
	}

	var starts []string
	if dir, err := os.Getwd(); err == nil {
		starts = append(starts, dir)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, dir := range starts {
		for {
			if isSource(dir) {
				return dir, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return "", errors.New("the gostfix source directory was not found, use -source")
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isSource(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "docker", "gostfix.Dockerfile"))
	return err == nil
}
