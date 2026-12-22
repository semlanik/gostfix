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

	"gostfix/wizard"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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

// writeFiles is replaced by tests.
var writeFiles = wizard.WriteFiles

func run(ctx context.Context, args []string, in io.Reader, out io.Writer, runner wizard.Runner) (err error) {
	flags := flag.NewFlagSet("gostfixwizard", flag.ContinueOnError)
	flags.SetOutput(out)
	source := flags.String("source", "", "gostfix source `directory` the image is built from (default: found automatically)")
	noStart := flags.Bool("no-start", false, "only write the files and print the commands that start the server")
	accessible := flags.Bool("accessible", false, "use plain prompts instead of full screen forms")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	sourceDir, err := findSource(*source)
	if err != nil {
		return err
	}
	fio := wizard.FormIO{In: in, Out: out, Accessible: *accessible}

	o, old, err := ask(ctx, fio, runner, sourceDir)
	if err != nil || old != nil && old.action == wizard.ActionKeep {
		return err
	}
	userGenerated, err := o.FillPasswords()
	if err != nil {
		return err
	}
	if err := o.Validate(); err != nil {
		return fmt.Errorf("the answers can't be used, nothing was written:\n%w", err)
	}
	now := time.Now()
	files, err := wizard.Plan(o, now)
	if err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}
	description := o.Summary()
	if old != nil {
		old.backup = wizard.BackupDir(o.DataDir, now)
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
		if err := old.backUp(ctx, runner, out, o.DataDir); err != nil {
			return err
		}
		if old.action == wizard.ActionRestore {
			files = old.inspection.Repair(files)
		}
		defer func() { err = old.addBackup(out, err) }()
	}
	if err := writeFiles(o.DataDir, files); err != nil {
		if old != nil {
			return fmt.Errorf("%w\nThe configuration may be incomplete, so the mail server stays stopped. Run gostfixwizard again, or put the backup back", err)
		}
		return err
	}
	fmt.Fprintf(out, "\nThe configuration is in %s\n", o.DataDir)

	manual := func(compose []string) {
		fmt.Fprintln(out, "\nStart the server with these commands:")
		for _, command := range wizard.ManualCommands(compose, o) {
			fmt.Fprintln(out, "  "+command)
		}
		if userGenerated {
			fmt.Fprintf(out, "\nGenerated password of %s, enter it when asked: %s\n", o.User.Email, o.User.Password)
		}
	}

	compose, err := wizard.DetectCompose(ctx, runner)
	if *noStart {
		manual(compose)
		return nil
	}
	if err != nil {
		manual(compose)
		return err
	}

	if err := wizard.Deploy(ctx, runner, compose, o, out); err != nil {
		if ctx.Err() != nil {
			return wizard.ErrAborted
		}
		return fmt.Errorf("%w\nFix the problem and run gostfixwizard again with the same data directory, your answers are kept", err)
	}

	summary := o.Summary() // of the user that was just created
	o.MarkUserCreated()
	if err := wizard.SaveState(o.DataDir, o); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nThe mail server is running.\n\n%s\n", summary)
	finish(out, compose, o, userGenerated)
	return nil
}

// ask returns the answers, and the existing installation if there is one.
func ask(ctx context.Context, fio wizard.FormIO, runner wizard.Runner, sourceDir string) (wizard.Options, *installation, error) {
	def := "/srv/gostfix"
	if home, err := os.UserHomeDir(); err == nil && os.Getuid() != 0 {
		def = filepath.Join(home, "gostfix-data")
	}
	dir, err := wizard.AskDataDir(ctx, fio, def)
	if err != nil {
		return wizard.Options{}, nil, err
	}
	state, err := wizard.InspectDataDir(dir)
	if err != nil {
		return wizard.Options{}, nil, err
	}

	o := wizard.DefaultOptions()
	switch state {
	case wizard.DirInstalled:
		return askExisting(ctx, fio, runner, dir, sourceDir)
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
	return o, nil, wizard.AskOptions(ctx, fio, &o)
}

func finish(out io.Writer, compose []string, o wizard.Options, userGenerated bool) {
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

func isSource(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "docker", "gostfix.Dockerfile"))
	return err == nil
}
