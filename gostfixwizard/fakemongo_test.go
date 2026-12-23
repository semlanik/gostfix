package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gostfix/wizard"
)

// mongoAccepts has the feature compatibility versions of the data that a release
// series starts with. The rest was refused by the real images.
var mongoAccepts = map[string][]string{
	"7.0": {"6.0", "7.0"},
	"8.0": {"7.0", "8.0"},
	"8.2": {"8.0", "8.2"},
	"8.3": {"8.0", "8.2", "8.3"},
	"9.0": {"8.0", "8.3", "9.0"},
}

// fakeMongo is the MongoDB of fakeDocker. Its data is in db/ of the data
// directory, so it is copied and replaced like the real one.
type fakeMongo struct {
	images  map[string]string // tags to series
	pulled  []string
	series  string // of the running container, "" if it is stopped
	checked bool   // gostfix read the data since the start of this version
	read    bool   // the wizard did
	noRaise bool   // raising the compatibility version has no effect
	wrong   []string
}

type mongoData struct {
	FCV    string
	Counts map[string]int
}

func newFakeMongo(eight string) *fakeMongo {
	return &fakeMongo{images: map[string]string{"7.0": "7.0", "8.0": "8.0", "8.2": "8.2", "8.3": "8.3", "8": eight, "9.0": "9.0"}, series: eight}
}

func (m *fakeMongo) state() string {
	if m.series == "" {
		return "exited"
	}
	return "running"
}

func mongoDataPath(dir string) string { return filepath.Join(dir, "db", "fake.json") }

func readMongoData(dir string) (d mongoData, err error) {
	data, err := os.ReadFile(mongoDataPath(dir))
	if err == nil {
		err = json.Unmarshal(data, &d)
	}
	return d, err
}

func writeMongoData(dir string, d mongoData) error {
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return os.WriteFile(mongoDataPath(dir), data, 0600)
}

var raiseSeries = regexp.MustCompile(`setFeatureCompatibilityVersion: "([^"]*)"`)

// run handles the commands that concern MongoDB. Not done: fakeDocker goes on.
func (m *fakeMongo) run(f *fakeDocker, command string, args []string, out io.Writer) (done bool, err error) {
	violation := func(format string, a ...any) { m.wrong = append(m.wrong, fmt.Sprintf(format, a...)+" at "+command) }
	switch {
	case strings.HasPrefix(command, "docker stop "):
		if slices.Contains(args, "b") {
			m.series = ""
		}
	case strings.HasSuffix(command, " stop -t 60 mongo"):
		m.series = ""
		return true, nil
	case strings.HasPrefix(command, "docker start "):
		if slices.Contains(args, "b") {
			err := m.start(f.dir)
			return err != nil, err
		}
	case strings.Contains(command, "cp -a /source/. /backup/"):
		if m.series != "" {
			violation("copied while MongoDB runs")
		}
	case strings.HasPrefix(command, "docker pull "):
		m.pulled = append(m.pulled, args[len(args)-1])
		if f.stopped {
			violation("downloaded while the server is stopped")
		}
		return true, nil
	case strings.Contains(command, " up "):
		all := strings.Contains(command, "--force-recreate")
		if all {
			m.series = ""
		}
		if err := m.start(f.dir); err != nil {
			return true, err
		}
		if all {
			return false, nil // the rest is the same as always
		}
		return true, nil
	case strings.Contains(command, "manage check-format"):
		if m.series == "" {
			return true, errors.New("no MongoDB")
		}
		m.checked = true
		return true, nil
	case strings.Contains(command, " exec ") && strings.Contains(command, " mongosh "):
		if m.series == "" {
			return true, errors.New("service \"mongo\" is not running")
		}
		data, err := readMongoData(f.dir)
		if err != nil {
			return true, err
		}
		if match := raiseSeries.FindStringSubmatch(command); match != nil {
			if !strings.Contains(command, "confirm: true") || match[1] != m.series {
				return true, fmt.Errorf("can't set %q on %s", match[1], m.series)
			}
			if !m.checked || !m.read {
				violation("raised without checks")
			}
			if !f.stopped {
				violation("raised while gostfix runs")
			}
			if m.noRaise {
				return true, nil
			}
			data.FCV = match[1]
			return true, writeMongoData(f.dir, data)
		}
		m.read = true
		answer, _ := json.Marshal(map[string]any{"version": m.series + ".7", "fcv": data.FCV, "counts": data.Counts})
		_, _ = fmt.Fprintf(out, "some warning\ngostfix-mongo:%s\n", answer)
		return true, nil
	}
	return false, nil
}

// start runs what compose.yaml says, like Docker does.
func (m *fakeMongo) start(dir string) error {
	compose, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	if err != nil {
		return err
	}
	tag := wizard.MongoTag(compose)
	series := m.images[tag]
	if series == "" {
		return fmt.Errorf("no image mongo:%s", tag)
	}
	data, err := readMongoData(dir)
	if err != nil {
		return err
	}
	if !slices.Contains(mongoAccepts[series], data.FCV) {
		return fmt.Errorf("MongoDB %s: invalid featureCompatibilityVersion %s, exit code 62", series, data.FCV)
	}
	if m.series != "" && m.series != series {
		m.wrong = append(m.wrong, m.series+" wasn't stopped before "+series)
	}
	if m.series != series {
		m.checked, m.read = false, false
	}
	m.series = series
	return nil
}
