package wizard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Runner executes external commands, tests replace it.
type Runner interface {
	Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error
}

// Step is one docker compose command of the deployment.
type Step struct {
	Title string
	Args  []string // arguments after "docker compose --project-directory DIR"
	Stdin string   // secret input, never shown
}

var (
	ErrNoCompose = errors.New("docker compose is not installed")
	ErrNoDaemon  = errors.New("the Docker daemon is not available")
)

// DetectCompose returns the command of Docker Compose v2 or later. It's returned
// together with ErrNoDaemon if only the daemon is missing.
func DetectCompose(ctx context.Context, r Runner) ([]string, error) {
	var compose []string
	var version bytes.Buffer
	if r.Run(ctx, nil, io.Discard, "docker", "compose", "version", "--short") == nil {
		compose = []string{"docker", "compose"}
	} else if r.Run(ctx, nil, &version, "docker-compose", "version", "--short") == nil &&
		!strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(version.String()), "v"), "1.") {
		compose = []string{"docker-compose"}
	} else {
		return nil, ErrNoCompose
	}
	if r.Run(ctx, nil, io.Discard, "docker", "info") != nil {
		return compose, ErrNoDaemon
	}
	return compose, nil
}

var startStep = Step{Title: "Start all services", Args: []string{"up", "-d", "--wait", "--force-recreate", "--remove-orphans"}}

// Steps returns the compose commands that deploy o. Repeating them is safe.
func Steps(o Options) []Step {
	var steps []Step
	if o.Mongo.Mode == MongoContainer {
		steps = append(steps, Step{Title: "Start MongoDB", Args: []string{"up", "-d", "--wait", serviceMongo}})
	}

	manage := []string{"run", "--rm", "-T", serviceGostfix, "manage"}
	if o.Migrate {
		steps = append(steps, Step{Title: "Migrate the data", Args: append(slices.Clone(manage), "migrate")})
	}
	if o.needsUser() {
		args := append(slices.Clone(manage), "user", "add", o.User.Email, "-password-stdin", "-update-existing")
		if o.User.FullName != "" {
			args = append(args, "-full-name", o.User.FullName)
		}
		steps = append(steps, Step{Title: "Create the default user", Args: args, Stdin: o.User.Password + "\n"})
	}
	for _, email := range o.User.ExtraEmails {
		steps = append(steps, Step{
			Title: "Add mailbox " + email,
			Args:  append(slices.Clone(manage), "email", "add", o.User.Email, email, "-skip-existing"),
		})
	}
	return append(steps, startStep)
}

func buildCommand(o Options, tag string, b Build) []string {
	command := []string{"docker", "build", "-t", tag}
	if b != (Build{}) {
		command = append(command,
			"--build-arg", "GOSTFIX_REVISION="+b.Revision,
			"--label", labelVersion+"="+b.Version,
			"--label", labelRevision+"="+b.Revision,
			"--label", labelFormat+"="+strconv.Itoa(b.DataFormat()))
	}
	return append(command, "-f", filepath.Join(o.SourceDir, "docker", "gostfix.Dockerfile"), o.SourceDir)
}

func (o Options) installedBuild() Build {
	if o.Installed == nil {
		return Build{}
	}
	return *o.Installed
}

func composeCommand(compose []string, o Options, args []string) []string {
	return slices.Concat(compose, []string{"--project-directory", o.DataDir}, args)
}

// BuildNew builds ImageNew and checks that it is want and that source still
// returns want. It returns the image ID. After an error the tag is gone.
func BuildNew(ctx context.Context, r Runner, o Options, want Build, source func(context.Context) (Build, error), out io.Writer) (imageID string, err error) {
	defer func() {
		if err != nil {
			DiscardImage(ctx, r, ImageNew)
		}
	}()
	if err := BuildImage(ctx, r, o, ImageNew, want, out); err != nil {
		return "", err
	}
	imageID, err = ImageID(ctx, r, ImageNew)
	if err == nil && imageID == "" {
		err = errors.New("the image that was built is missing")
	}
	if err == nil {
		err = VerifyImage(ctx, r, ImageNew, want)
	}
	if err != nil {
		return "", err
	}
	now, err := source(ctx)
	if err != nil {
		return "", err
	}
	if now != want {
		return "", fmt.Errorf("the source changed while the wizard ran, from %s to %s. Run gostfixwizard again", want, now)
	}
	return imageID, nil
}

// StartNew makes the image of BuildNew the installed one and starts a new
// installation with it.
func StartNew(ctx context.Context, r Runner, compose []string, o Options, imageID string, out io.Writer) error {
	if err := TagImage(ctx, r, imageID, imageTag); err != nil {
		return err
	}
	DiscardImage(ctx, r, ImageNew)
	if err := NoteUnknown(out, CheckComposeImage(ctx, r, compose, o.DataDir)); err != nil {
		return err
	}
	if err := Start(ctx, r, compose, o, out); err != nil {
		return err
	}
	return NoteUnknown(out, VerifyRunning(ctx, r, o.DataDir, imageID))
}

// DiscardImage removes a tag that may not exist. A tag that stays does no harm.
func DiscardImage(ctx context.Context, r Runner, tag string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_ = UntagImage(ctx, r, tag)
}

// BuildImage builds tag from the source directory. The zero Build adds no labels.
func BuildImage(ctx context.Context, r Runner, o Options, tag string, b Build, out io.Writer) error {
	return runStep(ctx, r, out, "Build the gostfix image", "", buildCommand(o, tag, b))
}

// Start runs the steps.
func Start(ctx context.Context, r Runner, compose []string, o Options, out io.Writer) error {
	for _, step := range Steps(o) {
		err := runStep(ctx, r, out, step.Title, step.Stdin, composeCommand(compose, o, step.Args))
		if err != nil {
			return err
		}
	}
	return nil
}

// Restart starts an installation as it is: its users exist, nothing is migrated.
func Restart(ctx context.Context, r Runner, compose []string, o Options, out io.Writer) error {
	return runStep(ctx, r, out, startStep.Title, "", composeCommand(compose, o, startStep.Args))
}

// CheckData runs the format check of the image gostfix:local. If want isn't 0
// it checks for this format instead of the one of the image.
func CheckData(ctx context.Context, r Runner, compose []string, o Options, want int, out io.Writer) error {
	args := []string{"run", "--rm", "-T", serviceGostfix, "manage", "check-format"}
	if want != 0 {
		args = append(args, "-expect", strconv.Itoa(want))
	}
	files, clean, err := useLocalImage(o.DataDir)
	if err != nil {
		return err
	}
	defer clean()
	return runStep(ctx, r, out, "Check the format of the data", "", composeCommand(append(slices.Clone(compose), files...), o, args))
}

// useLocalImage returns the arguments that make compose start gostfix:local with a
// hand-written compose.yaml, which names another image.
func useLocalImage(dir string) (args []string, clean func(), err error) {
	clean = func() {}
	path := filepath.Join(dir, composeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, clean, nil // compose reports it
	}
	if doc, err := readCompose(data); err != nil || doc.Services[serviceGostfix].Image == imageTag {
		return nil, clean, nil
	}
	tmp, err := os.MkdirTemp("", "gostfixwizard")
	if err != nil {
		return nil, clean, err
	}
	clean = func() { os.RemoveAll(tmp) }
	image := filepath.Join(tmp, composeFile)
	if err := os.WriteFile(image, []byte("services: {"+serviceGostfix+": {image: \""+imageTag+"\"}}\n"), 0600); err != nil {
		clean()
		return nil, func() {}, err
	}
	args = []string{"-f", path}
	if override := filepath.Join(dir, overrideFile); exists(override) {
		args = append(args, "-f", override)
	}
	return append(args, "-f", image), clean, nil
}

func runStep(ctx context.Context, r Runner, out io.Writer, title, stdin string, command []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintf(out, "==> %s\n", title)
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	if err := r.Run(ctx, in, out, command[0], command[1:]...); err != nil {
		return fmt.Errorf("%s: %w", title, err)
	}
	return nil
}

// ManualCommands returns the deployment as shell commands. The one that creates
// the user asks for the password.
func ManualCommands(compose []string, o Options) []string {
	if len(compose) == 0 {
		compose = []string{"docker", "compose"}
	}
	commands := []string{ShellCommand(buildCommand(o, imageTag, o.installedBuild()))}
	for _, step := range Steps(o) {
		args := step.Args
		if step.Stdin != "" {
			args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "-T" || arg == "-password-stdin" })
		}
		commands = append(commands, ShellCommand(composeCommand(compose, o, args)))
	}
	return commands
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// ShellCommand quotes the arguments where a shell needs it.
func ShellCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if !shellSafe.MatchString(arg) {
			arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
		quoted[i] = arg
	}
	return strings.Join(quoted, " ")
}
