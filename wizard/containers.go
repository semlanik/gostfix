package wizard

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
)

// projectName is the compose project of every installation.
const projectName = "gostfix"

// Container is a container of an installation.
type Container struct {
	ID      string
	Service string // name in compose.yaml
	Dir     string // data directory it was created from
	Running bool
	OneOff  bool   // created by "compose run"
	Project string // of compose
}

const containerFormat = `{{.ID}}|{{.State}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.service"}}|{{.Label "com.docker.compose.oneoff"}}|{{.Label "com.docker.compose.project.working_dir"}}`

// CheckDocker returns ErrNoDaemon if Docker doesn't answer. Containers may be
// running nevertheless.
func CheckDocker(ctx context.Context, r Runner) error {
	if err := r.Run(ctx, nil, io.Discard, "docker", "info"); err != nil {
		return fmt.Errorf("%w: %v", ErrNoDaemon, err)
	}
	return nil
}

func ImageExists(ctx context.Context, r Runner, image string) bool {
	return r.Run(ctx, nil, io.Discard, "docker", "image", "inspect", image) == nil
}

// ListContainers returns the containers of the compose project and all others
// that were created from dir.
func ListContainers(ctx context.Context, r Runner, dir string) ([]Container, error) {
	var out bytes.Buffer
	if err := r.Run(ctx, nil, &out, "docker", "ps", "-a", "--no-trunc", "--filter", "label=com.docker.compose.project", "--format", containerFormat); err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}

	var containers []Container
	for _, line := range strings.Split(out.String(), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "|", 6)
		if len(fields) != 6 {
			return nil, fmt.Errorf("malformed container line %q", line)
		}
		if fields[2] != projectName && fields[5] != dir {
			continue
		}

		running := true
		switch fields[1] {
		case "exited", "created", "dead":
			running = false
		}
		containers = append(containers, Container{
			ID:      fields[0],
			Service: fields[3],
			Dir:     fields[5],
			Project: fields[2],
			Running: running,
			OneOff:  strings.EqualFold(fields[4], "True"),
		})
	}
	return containers, nil
}

// StopContainers stops the running ones and makes sure that none is left.
func StopContainers(ctx context.Context, r Runner, out io.Writer, dir string, containers []Container) error {
	var ids []string
	for _, container := range containers {
		if container.Running {
			ids = append(ids, container.ID)
		}
	}

	var stopErr error
	if len(ids) > 0 {
		args := append([]string{"stop", "-t", "60"}, ids...)
		if err := r.Run(ctx, nil, out, "docker", args...); err != nil {
			stopErr = fmt.Errorf("stop containers: %w", err)
		}
	}

	remaining, err := ListContainers(ctx, r, dir)
	if err != nil {
		return err
	}
	if stopErr != nil {
		return stopErr
	}
	for _, container := range remaining {
		if container.Running {
			return fmt.Errorf("container %s is still running", container.Service)
		}
	}
	return nil
}

// StartContainers starts those that were running when containers was listed.
func StartContainers(ctx context.Context, r Runner, out io.Writer, containers []Container) error {
	var ids []string
	for _, container := range containers {
		if container.Running && !container.OneOff && container.Service == serviceMongo {
			ids = append(ids, container.ID)
		}
	}
	for _, container := range containers {
		if container.Running && !container.OneOff && container.Service != serviceMongo {
			ids = append(ids, container.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if err := r.Run(ctx, nil, out, "docker", append([]string{"start"}, ids...)...); err != nil {
		return fmt.Errorf("start containers: %w", err)
	}
	return nil
}
