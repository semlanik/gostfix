package wizard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrOtherImage tells that the server isn't or wouldn't be the wanted one.
var ErrOtherImage = errors.New("another image of gostfix is used")

// OtherImageReasons is shown whenever compose starts another image.
const OtherImageReasons = "Look for a compose.override.yaml in the data directory, and for the variable COMPOSE_FILE in the environment"

// VerifyImage checks that the gostfix in image is want.
func VerifyImage(ctx context.Context, r Runner, image string, want Build) error {
	got, err := ProgramBuild(ctx, r, image)
	if err != nil {
		return fmt.Errorf("the version of the new image can't be checked: %w", err)
	}
	if got != want {
		return fmt.Errorf("the new image has gostfix %s with data format %d instead of %s with data format %d", got, got.DataFormat(), want, want.DataFormat())
	}
	return nil
}

// RunningImage returns the image ID of the server of a data directory.
func RunningImage(ctx context.Context, r Runner, dir string) (string, error) {
	return inspectRunning(ctx, r, dir, "{{.Image}}")
}

// Serves tells whether the health check of the running gostfix succeeds. A container
// that ends and starts again and again runs for moments, too.
func Serves(ctx context.Context, r Runner, dir string) bool {
	health, err := inspectRunning(ctx, r, dir, "{{if .State.Health}}{{.State.Health.Status}}{{else}}unknown{{end}}")
	return err == nil && health == "healthy"
}

// inspectRunning asks docker about the container of gostfix.
func inspectRunning(ctx context.Context, r Runner, dir, format string) (string, error) {
	containers, err := ListContainers(ctx, r, dir)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(containers, func(c Container) bool {
		return c.Service == serviceGostfix && c.Dir == dir && c.Running && !c.OneOff
	})
	if i < 0 {
		return "", errors.New("no container of gostfix runs")
	}
	var out bytes.Buffer
	err = r.Run(ctx, nil, &out, "docker", "inspect", "--type", "container", "--format", format, containers[i].ID)
	id := strings.TrimSpace(out.String())
	if err != nil {
		return "", fmt.Errorf("docker inspect: %w: %s", err, id)
	}
	if id == "" {
		return "", errors.New("docker inspect: no answer")
	}
	return id, nil
}

// VerifyRunning returns ErrOtherImage if the server of dir runs another image.
// Other errors mean that it isn't known.
func VerifyRunning(ctx context.Context, r Runner, dir, imageID string) error {
	id, err := RunningImage(ctx, r, dir)
	if err != nil {
		return err
	}
	if id != imageID {
		return fmt.Errorf("%w: the server runs, but not with the image of the wizard. %s", ErrOtherImage, OtherImageReasons)
	}
	return nil
}

// CheckComposeImage returns ErrOtherImage if compose would start another image
// of gostfix than the wizard builds. Other errors mean that it isn't known.
func CheckComposeImage(ctx context.Context, r Runner, compose []string, dir string) error {
	return checkComposeImage(ctx, r, composeCommand(compose, Options{DataDir: dir}, nil))
}

// CheckComposeFiles does the same for files that aren't in the data directory
// yet, and returns every error: compose has to understand them.
func CheckComposeFiles(ctx context.Context, r Runner, compose []string, dir string, files []File) error {
	tmp, err := os.MkdirTemp("", "gostfixwizard")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	command := slices.Clone(compose)
	override := filepath.Join(dir, overrideFile)
	if exists(override) && !slices.ContainsFunc(files, func(f File) bool { return f.Path == overrideFile }) {
		data, err := os.ReadFile(override) // it stays
		if err != nil {
			return err
		}
		files = append(slices.Clone(files), File{Path: overrideFile, Data: data})
	}
	for _, name := range []string{composeFile, overrideFile} {
		for _, f := range files {
			if f.Path != name {
				continue
			}
			path := filepath.Join(tmp, name)
			if err := os.WriteFile(path, f.Data, 0600); err != nil {
				return err
			}
			command = append(command, "-f", path)
		}
	}
	return checkComposeImage(ctx, r, append(command, "--project-directory", dir))
}

func checkComposeImage(ctx context.Context, r Runner, command []string) error {
	images, err := composeImages(ctx, r, command)
	if err != nil {
		return err
	}
	image := images[serviceGostfix]
	if image == "" {
		return errors.New("compose config: gostfix has no image")
	}
	if image != imageTag {
		return fmt.Errorf("%w: compose would start %s instead of %s. %s", ErrOtherImage, image, imageTag, OtherImageReasons)
	}
	return nil
}

// CheckMongoImage returns ErrOtherImage if compose would start another MongoDB
// than compose.yaml names: a new tag in this file would have no effect.
func CheckMongoImage(ctx context.Context, r Runner, compose []string, dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, composeFile))
	if err != nil {
		return err
	}
	doc, err := readCompose(data)
	if err != nil {
		return err
	}
	images, err := composeImages(ctx, r, composeCommand(compose, Options{DataDir: dir}, nil))
	if err != nil {
		return err
	}
	if want, got := doc.Services[serviceMongo].Image, images[serviceMongo]; want != got {
		return fmt.Errorf("%w: compose would start MongoDB from %q instead of %q in %s. %s", ErrOtherImage, got, want, composeFile, OtherImageReasons)
	}
	return nil
}

// composeImages returns the images of all services.
func composeImages(ctx context.Context, r Runner, command []string) (map[string]string, error) {
	command = append(command, "config", "--format", "json")
	var out bytes.Buffer
	// The answer is the whole configuration, so no error may contain it.
	if err := r.Run(ctx, nil, &out, command[0], command[1:]...); err != nil {
		return nil, fmt.Errorf("compose config: %w", err)
	}
	var config struct {
		Services map[string]struct{ Image string }
	}
	text := "\n" + out.String() // with warnings
	start := strings.Index(text, "\n{")
	if start < 0 || json.NewDecoder(strings.NewReader(text[start:])).Decode(&config) != nil {
		return nil, errors.New("compose config: unexpected answer")
	}
	images := map[string]string{}
	for name, service := range config.Services {
		images[name] = service.Image
	}
	return images, nil
}

// NoteUnknown returns only ErrOtherImage. Another error of a check becomes a
// note: the server may be fine.
func NoteUnknown(out io.Writer, err error) error {
	if err == nil || errors.Is(err, ErrOtherImage) {
		return err
	}
	fmt.Fprintf(out, "Note: it couldn't be checked which images are used: %v\n", err)
	return nil
}

// InstalledBuild tells what image is. note is not empty if there is a doubt.
func InstalledBuild(ctx context.Context, r Runner, image string) (b Build, note string) {
	// An image without readable labels is unknown, as one from before the labels.
	labels, _ := ImageBuild(ctx, r, image)
	b, err := ProgramBuild(ctx, r, image)
	switch {
	case errors.Is(err, ErrNoVersion):
		return labels, ""
	case err != nil:
		return labels, fmt.Sprintf("the installed gostfix couldn't be asked for its version, %s is only what the label of its image says: %s", labels, oneLine(err))
	case labels != (Build{}) && labels != b:
		return b, fmt.Sprintf("the label of the installed image says gostfix %s, but the program in it is %s", labels, b)
	}
	return b, ""
}
