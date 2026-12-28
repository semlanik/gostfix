package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gostfix/internal/build"
	"gostfix/wizard"
)

// installedBuild is the source that the tests run with, and the image that
// fakeDocker has.
var installedBuild = wizard.Build{Version: build.Version, Revision: "111111111111", Format: build.DataFormat}

// fakeDocker behaves like Docker with an installation whose containers run.
type fakeDocker struct {
	mongoImage string // what compose starts, "": the one of the files
	fakeRunner
	dir     string
	stopped bool
	health  string                    // of the running gostfix, "" is healthy
	noStop  bool                      // "docker stop" has no effect
	hook    func(command string)      // called before every command
	broken  func(command string) bool // these commands fail

	startErr error // what is wrong with the context of "docker start"

	tags   map[string]string       // to image IDs
	images map[string]wizard.Build // by ID
	runs   string                  // image ID of the containers

	programs map[string]wizard.Build // what the program of an image ID says, if it isn't the labels
	silent   map[string]bool         // image IDs whose program doesn't know -version
	wrongArg bool                    // builds ignore --build-arg
	composes string                  // image that compose starts, "" is gostfix:local
	starts   string                  // image ID that a start uses, whatever compose says
	distance string                  // answer of "git rev-list", "" is one commit newer

	project string // of the containers, "" is gostfix
	removed bool   // there are no containers
	certbot bool   // the container of older versions runs

	mongo *fakeMongo // nil: MongoDB isn't looked at
}

// imageID is the same for equal builds, like with the cache of Docker.
func imageID(b wizard.Build) string {
	return "sha256:" + strings.ReplaceAll(fmt.Sprint(b.Version, b.Revision, b.Format), " ", "-")
}

func (f *fakeDocker) init() {
	if f.tags == nil {
		f.runs = imageID(installedBuild)
		f.tags = map[string]string{"gostfix:local": f.runs}
		f.images = map[string]wizard.Build{f.runs: installedBuild}
	}
}

// find returns the ID of a tag or an ID, or "".
func (f *fakeDocker) find(name string) string {
	if id := f.tags[name]; id != "" {
		return id
	}
	if _, ok := f.images[name]; ok {
		return name
	}
	return ""
}

func (f *fakeDocker) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	f.init()
	command := strings.Join(append([]string{name}, args...), " ")
	if f.hook != nil {
		f.hook(command)
	}
	fails := f.fail != "" && strings.Contains(command, f.fail) || f.broken != nil && f.broken(command)
	starts := strings.Contains(command, " up ") && strings.Contains(command, "--force-recreate")
	if starts { // also containers of a failed start run
		f.stopped = false
		f.runs = f.tags[f.composed(args)]
		f.removed, f.certbot = false, false // --remove-orphans
		f.project = f.projectIn(args)
		if f.starts != "" {
			f.runs = f.starts
		}
	}
	if fails {
		f.commands = append(f.commands, command)
		return errors.New("command failed")
	}
	record := func() { f.commands = append(f.commands, command) }
	if f.mongo != nil {
		if done, err := f.mongo.run(f, command, args, out); done {
			record()
			return err
		}
	}
	switch {
	case strings.HasPrefix(command, "docker ps "):
		record()
		state := "running"
		if f.stopped {
			state = "exited"
		}
		if f.removed {
			return nil
		}
		if f.certbot {
			_, _ = io.WriteString(out, "c|running|gostfix|certbot|False|"+f.dir+"\n")
		}
		project := f.project
		if project == "" {
			project = "gostfix"
		}
		for i, service := range []string{"gostfix", "mongo"} {
			if service == "mongo" && f.mongo != nil {
				state = f.mongo.state()
			}
			_, _ = io.WriteString(out, string(rune('a'+i))+"|"+state+"|"+project+"|"+service+"|False|"+f.dir+"\n")
		}
		return nil
	case strings.Contains(command, "cp -a /source/. /backup/"):
		record()
		return copyMounts(args)
	case strings.HasSuffix(command, " down --remove-orphans"):
		if i := slices.Index(args, "-p"); args[i+1] == f.project || args[i+1] == "gostfix" && f.project == "" {
			f.removed = true
		}
	case command == "docker stop c":
		f.certbot = false
	case command == "docker start c":
		f.certbot = true
	case strings.HasPrefix(command, "docker stop "):
		f.stopped = !f.noStop
	case strings.HasPrefix(command, "docker start "):
		if deadline, ok := ctx.Deadline(); ctx.Err() != nil || !ok || time.Until(deadline) > 2*time.Minute {
			f.startErr = errors.New("containers have to be started with a context that isn't cancelled and ends within 2 minutes")
			return f.startErr
		}
		f.stopped = false
	case strings.HasPrefix(command, "docker build "):
		record()
		return f.build(args)
	case strings.HasPrefix(command, "docker image inspect "):
		record()
		return f.inspectImage(args, out)
	case strings.HasPrefix(command, "docker inspect --type container "):
		record()
		if strings.Contains(command, ".State.Health") {
			health := f.health
			if health == "" {
				health = "healthy"
			}
			_, _ = io.WriteString(out, health+"\n")
			return nil
		}
		_, _ = io.WriteString(out, f.runs+"\n")
		return nil
	case versionQuestion.MatchString(command):
		record()
		return f.askVersion(f.find(args[len(args)-3]), out)
	case strings.HasSuffix(command, " config --format json"):
		record()
		mongo := ""
		if found := mongoImage.FindAllStringSubmatch(f.composeText(args), -1); len(found) > 0 {
			mongo = found[len(found)-1][1]
		}
		if f.mongoImage != "" {
			mongo = f.mongoImage
		}
		answerConfig(out, f.composed(args), mongo)
		return nil
	case strings.Contains(command, " rev-list "):
		record()
		if f.distance == "" {
			f.distance = "0\t1\n" // the source is newer
		}
		_, _ = io.WriteString(out, f.distance)
		return nil
	case strings.HasPrefix(command, "docker tag "):
		record()
		id := f.find(args[1])
		if id == "" {
			return errors.New("no such image")
		}
		f.tags[args[2]] = id
		return nil
	case strings.HasPrefix(command, "docker image rm "):
		record()
		id := f.tags[args[2]]
		if id == "" {
			return errors.New("no such image")
		}
		delete(f.tags, args[2])
		if !slices.Contains(slices.Collect(maps.Values(f.tags)), id) && f.runs != id {
			delete(f.images, id)
		}
		return nil
	}
	return f.fakeRunner.Run(ctx, stdin, out, name, args...)
}

var (
	mongoImage     = regexp.MustCompile(`image: "?(mongo:[\w.-]+)`)
	composeImage   = regexp.MustCompile(`image: "?(gostfix:[\w.-]+)`)
	composeProject = regexp.MustCompile(`(?m)^name: (\S+)`)
)

// composeText returns the files that compose reads.
func (f *fakeDocker) composeText(args []string) string {
	var text []byte
	for i, arg := range args {
		if arg == "-f" {
			data, _ := os.ReadFile(args[i+1])
			text = append(append(text, data...), '\n')
		}
	}
	if len(text) == 0 {
		text, _ = os.ReadFile(filepath.Join(f.dir, "compose.yaml"))
	}
	return string(text)
}

// composed returns the image of gostfix, the last file counts.
func (f *fakeDocker) composed(args []string) string {
	if f.composes != "" {
		return f.composes
	}
	if found := composeImage.FindAllStringSubmatch(f.composeText(args), -1); len(found) > 0 {
		return found[len(found)-1][1]
	}
	return "gostfix:local"
}

func (f *fakeDocker) projectIn(args []string) string {
	if found := composeProject.FindStringSubmatch(f.composeText(args)); found != nil {
		return found[1]
	}
	return "gostfix"
}

func (f *fakeDocker) askVersion(id string, out io.Writer) error {
	b, ok := f.images[id]
	if program, other := f.programs[id]; other {
		b, ok = program, true
	}
	if !ok {
		_, _ = io.WriteString(out, "Unable to find image\n")
		return errors.New("exit status 125")
	}
	if f.silent[id] {
		_, _ = io.WriteString(out, "flag provided but not defined: -version\nUsage of gostfix:\n")
		return errors.New("exit status 2")
	}
	answerVersion(out, b)
	return nil
}

func (f *fakeDocker) build(args []string) error {
	var b wizard.Build
	argument := ""
	tag := ""
	for i, arg := range args {
		if arg == "-t" {
			tag = args[i+1]
		}
		if arg == "--build-arg" {
			argument = strings.TrimPrefix(args[i+1], "GOSTFIX_REVISION=")
		}
		if arg != "--label" {
			continue
		}
		key, value, _ := strings.Cut(args[i+1], "=")
		switch key {
		case "org.gostfix.version":
			b.Version = value
		case "org.gostfix.revision":
			b.Revision = value
		case "org.gostfix.format":
			b.Format, _ = strconv.Atoi(value)
		}
	}
	if tag == "" {
		return errors.New("no tag")
	}
	f.images[imageID(b)] = b
	f.tags[tag] = imageID(b)
	delete(f.programs, imageID(b))
	if f.wrongArg {
		argument = ""
	}
	if argument != b.Revision {
		program := b
		program.Revision = argument
		if f.programs == nil {
			f.programs = map[string]wizard.Build{}
		}
		f.programs[imageID(b)] = program
	}
	return nil
}

func (f *fakeDocker) inspectImage(args []string, out io.Writer) error {
	id := f.find(args[len(args)-1])
	if id == "" {
		_, _ = io.WriteString(out, "Error: No such image\n")
		return errors.New("exit status 1")
	}
	format := strings.Join(args, " ")
	if strings.Contains(format, "{{.Id}}") {
		_, _ = io.WriteString(out, id+"\n")
	} else if strings.Contains(format, "org.gostfix.version") {
		b := f.images[id]
		number := ""
		if b.Format != 0 {
			number = strconv.Itoa(b.Format)
		}
		_, _ = io.WriteString(out, b.Version+"|"+b.Revision+"|"+number+"\n")
	}
	return nil
}

func (f *fakeDocker) index(part string) int {
	return slices.IndexFunc(f.commands, func(c string) bool { return strings.Contains(c, part) })
}

// copyMounts copies what is mounted at /source to the directory mounted at /backup.
func copyMounts(args []string) error {
	mounts := map[string]string{}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "type=bind,") {
			continue
		}
		fields, err := csv.NewReader(strings.NewReader(arg)).Read()
		if err != nil {
			return err
		}
		var source, target string
		for _, field := range fields {
			if value, ok := strings.CutPrefix(field, "source="); ok {
				source = value
			} else if value, ok := strings.CutPrefix(field, "target="); ok {
				target = value
			}
		}
		mounts[target] = source
	}
	if mounts["/source"] == "" || mounts["/backup"] == "" {
		return fmt.Errorf("mounts of the copy: %q", mounts)
	}
	return os.CopyFS(mounts["/backup"], os.DirFS(mounts["/source"]))
}
