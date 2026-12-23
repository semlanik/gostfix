package wizard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoVersion is returned for programs from before the option -version.
var ErrNoVersion = errors.New("this gostfix can't tell its version")

// ProgramBuild asks the gostfix in image.
func ProgramBuild(ctx context.Context, r Runner, image string) (Build, error) {
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	var output bytes.Buffer
	err := r.Run(runCtx, nil, &output, "docker",
		"run", "--rm", "--pull", "never", "--network", "none",
		"--entrypoint", "/gostfix/bin/gostfix", image, "-version", "-json")
	trimmed := strings.TrimSpace(output.String())

	if err != nil {
		if strings.Contains(output.String(), "flag provided but not defined") {
			return Build{}, fmt.Errorf("%w: %v", ErrNoVersion, err)
		}
		return Build{}, fmt.Errorf("gostfix: %w: %s", err, trimmed)
	}

	var last string
	for _, line := range strings.Split(output.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "{") {
			last = line
		}
	}

	var build Build
	if last == "" || json.Unmarshal([]byte(last), &build) != nil || build.Version == "" || build.Format < 1 {
		return Build{}, fmt.Errorf("invalid gostfix version output: %s", trimmed)
	}
	return build, nil
}
