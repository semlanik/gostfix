package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gostfix/wizard"
)

var mongoCounts = map[string]int{"users": 2, "emails": 2, "mb01": 15}

// existingMongo is an installation with the image mongo:tag, eight is the
// release that the tag "8" means.
func existingMongo(t *testing.T, tag, eight, fcv string) (string, *fakeDocker) {
	t.Helper()
	dir, docker := existing(t)
	setMongoTag(t, dir, tag)
	docker.mongo = newFakeMongo(eight)
	docker.mongo.series = docker.mongo.images[tag]
	if err := writeMongoData(dir, mongoData{FCV: fcv, Counts: mongoCounts}); err != nil {
		t.Fatal(err)
	}
	return dir, docker
}

// setMongoTag makes compose.yaml the one of a wizard that installed this tag.
func setMongoTag(t *testing.T, dir, tag string) {
	t.Helper()
	compose := regexp.MustCompile(`image: mongo:\S+`).ReplaceAllString(read(t, dir, "compose.yaml"), "image: mongo:"+tag)
	writeFile(t, filepath.Join(dir, "compose.yaml"), compose)
	editState(t, dir, func(s map[string]any) {
		s["generated"].(map[string]any)["compose.yaml"] = wizard.Hash([]byte(compose))
	})
}

func editState(t *testing.T, dir string, edit func(map[string]any)) {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(read(t, dir, "gostfixwizard.json")), &s); err != nil {
		t.Fatal(err)
	}
	edit(s)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "gostfixwizard.json"), string(data))
}

// choice returns the number of a choice in the menu, or "".
func choice(t *testing.T, docker *fakeDocker, dir, label string) string {
	t.Helper()
	before := len(docker.commands)
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	docker.commands = docker.commands[:before]
	match := regexp.MustCompile(`(?m)^\W*(\d+)[.)] ` + label).FindStringSubmatch(out)
	if match == nil {
		return ""
	}
	return match[1]
}

const updateLabel, finishLabel = "Update MongoDB from ", "Finish the update of MongoDB"

func updateMongoDB(t *testing.T, docker *fakeDocker, dir string, answers ...string) (string, error) {
	t.Helper()
	number := choice(t, docker, dir, updateLabel)
	if number == "" {
		t.Fatal("the update isn't offered")
	}
	return runWizard(t, docker, nil, append([]string{dir, number}, answers...)...)
}

// mongoIs checks the end of an update or of going back.
func mongoIs(t *testing.T, docker *fakeDocker, dir, tag, series, fcv string) {
	t.Helper()
	data, err := readMongoData(dir)
	if err != nil || data.FCV != fcv || !maps.Equal(data.Counts, mongoCounts) {
		t.Errorf("data = %+v, %v, want the compatibility version %s", data, err, fcv)
	}
	if docker.mongo.series != series || docker.stopped {
		t.Errorf("MongoDB %q runs, stopped = %v, want %s", docker.mongo.series, docker.stopped, series)
	}
	if got := wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))); got != tag {
		t.Errorf("compose.yaml has mongo:%s, want %s", got, tag)
	}
	if len(docker.mongo.wrong) != 0 {
		t.Errorf("wrong order: %q", docker.mongo.wrong)
	}
	if read(t, dir, "mail", "alice") != "mail" {
		t.Error("the mail is gone")
	}
	var s wizard.Options
	if err := json.Unmarshal([]byte(read(t, dir, "gostfixwizard.json")), &s); err != nil || s.Attempt != nil || s.MongoUpdate != nil {
		t.Errorf("the state isn't finished: %+v, %+v, %v", s.Attempt, s.MongoUpdate, err)
	}
}

func TestMongoUpdate(t *testing.T) {
	for _, tt := range []struct {
		tag, eight, fcv string
		pulled          []string
	}{
		{"8", "8.3", "8.3", []string{"mongo:9.0"}},
		{"8", "8.3", "8.2", []string{"mongo:9.0"}}, // the image moved, the data didn't
		{"8", "8.3", "8.0", []string{"mongo:9.0"}},
		{"8", "8.2", "8.2", []string{"mongo:8.3", "mongo:9.0"}},
		{"8", "8.0", "8.0", []string{"mongo:9.0"}},
		{"8.0", "8.3", "7.0", []string{"mongo:9.0"}},
		{"7.0", "8.3", "7.0", []string{"mongo:8.0", "mongo:9.0"}},
	} {
		t.Run(tt.tag+" is "+tt.eight+" with "+tt.fcv, func(t *testing.T) {
			dir, docker := existingMongo(t, tt.tag, tt.eight, tt.fcv)
			before := configuration(t, dir)
			var written []string // MongoDB tags, by the function that survives a power loss
			defer func(original func(string, []wizard.File) error) { writeFiles = original }(writeFiles)
			writeFiles = func(dir string, files []wizard.File) error {
				for _, f := range files {
					if f.Path == "compose.yaml" {
						written = append(written, "mongo:"+wizard.MongoTag(f.Data))
					}
				}
				return wizard.WriteFiles(dir, files)
			}
			docker.hook = func(command string) {
				if strings.Contains(command, " up ") {
					var s wizard.Options
					_ = json.Unmarshal([]byte(read(t, dir, "gostfixwizard.json")), &s)
					if s.Attempt == nil || !s.Attempt.AllData || s.Attempt.Mongo != tt.tag || s.MongoUpdate == nil {
						t.Errorf("a crash at %q would lose the way back: %+v", command, s.Attempt)
					}
				}
			}
			out, err := updateMongoDB(t, docker, dir, "y")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
			if !slices.Equal(docker.mongo.pulled, tt.pulled) {
				t.Errorf("pulled %q, want %q", docker.mongo.pulled, tt.pulled)
			}
			if !slices.Equal(written, tt.pulled) {
				t.Errorf("compose.yaml got %q, want %q", written, tt.pulled)
			}
			inOrder(t, docker, "docker pull", "docker stop", "/source", " up -d --wait mongo", "check-format", " stop -t 60 mongo", " up -d --wait mongo", "check-format", "--force-recreate")
			if docker.index("docker build") >= 0 || docker.runs != imageID(installedBuild) {
				t.Error("gostfix was touched")
			}
			backup := oneBackup(t, dir, out)
			want := wizard.Recovery{Origin: wizard.OriginWizard, Build: installedBuild, ImageID: imageID(installedBuild), Backup: backup, AllData: true, Mongo: tt.tag}
			if s := stateOf(t, dir); s.Previous != nil && !s.Previous.Stopped.IsZero() {
				want.Stopped = s.Previous.Stopped
			}
			if s := stateOf(t, dir); s.Previous == nil || s.Previous.Stopped.IsZero() || *s.Previous != want {
				t.Errorf("Previous = %+v, want %+v", s.Previous, want)
			}
			if data, err := readMongoData(backup); err != nil || data.FCV != tt.fcv {
				t.Errorf("backup = %+v, %v", data, err)
			}
			if docker.tags["gostfix:previous"] != imageID(installedBuild) {
				t.Errorf("tags = %v", docker.tags)
			}
			after := configuration(t, dir)
			before["compose.yaml"] = strings.Replace(before["compose.yaml"], "mongo:"+tt.tag, "mongo:9.0", 1)
			sameConfiguration(t, before, after)

			// It counts as written by the wizard, and there is nothing more to do.
			if hash := wizard.Hash([]byte(after["compose.yaml"])); !strings.Contains(read(t, dir, "gostfixwizard.json"), hash) {
				t.Error("compose.yaml counts as changed by hand")
			}
			if choice(t, docker, dir, updateLabel) != "" {
				t.Error("the update is offered again")
			}
		})
	}
}

func TestMongoUpdateIsExplained(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.2", "8.2")
	parent := filepath.Dir(dir)
	before := snapshot(t, parent)
	for _, answer := range []string{"n", ""} {
		out, err := updateMongoDB(t, docker, dir, answer)
		if !errors.Is(err, wizard.ErrAborted) {
			t.Fatalf("%v\n%s", err, out)
		}
		contains(t, out, "8.3", "9.0", "will be stopped", dir+"-", "will only be in")
	}
	if after := snapshot(t, parent); after != before || len(docker.mongo.pulled) != 0 || docker.stopped {
		t.Errorf("something happened: %q", docker.commands)
	}
}

func TestMongoUpdateKeepsHandChanges(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	path := filepath.Join(dir, "compose.yaml")
	mine := "# mine\n" + read(t, path)
	writeFile(t, path, mine)
	if out, err := updateMongoDB(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := strings.Replace(mine, "mongo:8", "mongo:9.0", 1)
	if got := read(t, path); got != want {
		t.Errorf("compose.yaml is\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(read(t, dir, "gostfixwizard.json"), wizard.Hash([]byte(want))) {
		t.Error("the change by hand is forgotten")
	}
}

func TestMongoUpdateWithoutStart(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	number := choice(t, docker, dir, updateLabel)
	parent := filepath.Dir(dir)
	before := snapshot(t, parent)
	docker.commands = nil
	out, err := runWizard(t, docker, []string{"-no-start"}, dir, number, "y")
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("%v\n%s", err, out)
	}
	onlyRead(t, docker, parent, before)
}

func TestMongoUpdateFailsBefore(t *testing.T) {
	for _, during := range []string{"mongosh", "docker pull mongo:9.0", "docker stop", "/source"} {
		t.Run(during, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.2", "8.2")
			config := configuration(t, dir)
			docker.fail = during
			out, err := updateMongoDB(t, docker, dir, "y")
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "nothing was changed") {
				t.Fatalf("%v\n%s", err, out)
			}
			docker.fail = ""
			mongoIs(t, docker, dir, "8", "8.2", "8.2")
			sameConfiguration(t, config, configuration(t, dir))
			if s := stateOf(t, dir); s.Previous != nil {
				t.Errorf("Previous = %+v", s.Previous)
			}
		})
	}
}

// failMongo breaks the first command that matches after 9.0 is in compose.yaml.
func failMongo(t *testing.T, docker *fakeDocker, dir, part string) {
	failed := false
	docker.broken = func(command string) bool {
		if failed || !strings.Contains(command, part) || wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) != "9.0" {
			return false
		}
		failed = true
		return true
	}
}

func TestMongoUpdateFailsAndGoesBack(t *testing.T) {
	for _, part := range []string{"--wait mongo", "gostfix-mongo", "check-format", "setFeatureCompatibilityVersion", "--force-recreate"} {
		t.Run(part, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.3", "8.3")
			config := configuration(t, dir)
			failMongo(t, docker, dir, part)
			out, err := updateMongoDB(t, docker, dir, "y", "")
			if err == nil {
				t.Fatalf("no error\n%s", out)
			}
			contains(t, out, "Go back to", "with MongoDB 8?")
			contains(t, err.Error(), "went back")
			mongoIs(t, docker, dir, "8", "8.3", "8.3")
			sameConfiguration(t, config, configuration(t, dir))
		})
	}
}

// Every failure after the backup offers going back, also on the way to 8.0.
func TestMongoUpdateFailsEverywhere(t *testing.T) {
	wentBack := 0
	for number := 0; ; number++ {
		dir, docker := existingMongo(t, "7.0", "8.3", "7.0")
		update := choice(t, docker, dir, updateLabel)
		failed, copied, n := "", false, 0
		docker.broken = func(command string) bool {
			if !copied || failed != "" {
				copied = copied || strings.Contains(command, "cp -a /source/. /backup/")
				return false
			}
			n++
			if n <= number {
				return false
			}
			failed = command
			return true
		}
		out, err := runWizard(t, docker, nil, dir, update, "y", "")
		if failed == "" {
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			break
		}
		if err == nil {
			// Tags only protect the image, and gostfix:local is the same one here.
			// A server that is healthy, but can't be checked, is only a note.
			onlyNote := (strings.HasPrefix(failed, "docker ps ") || strings.HasPrefix(failed, "docker inspect ") || strings.HasSuffix(failed, " config --format json")) &&
				strings.Contains(out, "couldn't be checked")
			if !onlyNote && !strings.HasPrefix(failed, "docker image ") && !(strings.HasPrefix(failed, "docker tag ") && strings.HasSuffix(failed, " gostfix:previous")) {
				t.Errorf("the failure of %q is ignored", failed)
			}
			mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
		} else {
			wentBack++
			contains(t, err.Error(), "went back")
			mongoIs(t, docker, dir, "7.0", "7.0", "7.0")
		}
		if t.Failed() {
			t.Fatalf("%q failed: %v", failed, err)
		}
	}
	if wentBack < 12 { // start, read, check, raise of three versions
		t.Errorf("only %d failures were tried", wentBack)
	}
}

func TestMongoUpdateCantWrite(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	defer func(original func(string, []wizard.File) error) { writeFiles = original }(writeFiles)
	writeFiles = func(string, []wizard.File) error { return errors.New("disk full") }
	out, err := updateMongoDB(t, docker, dir, "y", "y")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "disk full", "went back")
	mongoIs(t, docker, dir, "8", "8.3", "8.3")
}

func TestMongoUpdateWrongResult(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*fakeMongo)
		want   string
	}{
		"other version in the image": {func(m *fakeMongo) { m.images["9.0"] = "8.3" }, "8.3"},
		"not raised":                 {func(m *fakeMongo) { m.noRaise = true }, "compatibility version"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.3", "8.3")
			tt.change(docker.mongo)
			out, err := updateMongoDB(t, docker, dir, "y", "y")
			if err == nil {
				t.Fatalf("not noticed\n%s", out)
			}
			contains(t, err.Error(), tt.want, "went back")
			mongoIs(t, docker, dir, "8", "8.3", "8.3")
		})
	}
}

func TestCompareMongoMinorVersion(t *testing.T) {
	o := wizard.Options{DataDir: t.TempDir(), MongoUpdate: &wizard.MongoUpdate{}}
	compose := []byte("services:\n  mongo:\n    image: mongo:8.3\n")
	if err := os.WriteFile(filepath.Join(o.DataDir, wizard.ComposeFile), compose, 0600); err != nil {
		t.Fatal(err)
	}
	for version, ok := range map[string]bool{"8.3.1": true, "8.2.9": false, "8.30.0": false} {
		if err := compareMongo(o, wizard.MongoStatus{Version: version}); (err == nil) != ok {
			t.Errorf("%s instead of 8.3: %v", version, err)
		}
	}
}

func TestMongoUpdateFailsAndIsFinished(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	failMongo(t, docker, dir, "--wait mongo")
	out, err := updateMongoDB(t, docker, dir, "y", "n")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, err.Error(), "may not run", firstBackup(t, dir))
	reboot(docker, false)
	if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, finishLabel), "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
}

func TestMongoUpdateLosesDocuments(t *testing.T) {
	for name, counts := range map[string]map[string]int{
		"fewer":      {"users": 2, "emails": 2, "mb01": 14},
		"collection": {"users": 2, "emails": 2},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.3", "8.3")
			docker.hook = func(command string) {
				if strings.HasSuffix(command, "--wait mongo") && wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) == "9.0" {
					_ = writeMongoData(dir, mongoData{FCV: "8.3", Counts: counts})
				}
			}
			out, err := updateMongoDB(t, docker, dir, "y", "y")
			if err == nil {
				t.Fatalf("not noticed\n%s", out)
			}
			contains(t, err.Error(), "mb01")
			docker.hook = nil
			mongoIs(t, docker, dir, "8", "8.3", "8.3")
		})
	}
}

func TestMongoGoBackLater(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	config := configuration(t, dir)
	if out, err := updateMongoDB(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeFile(t, filepath.Join(dir, "mail", "new"), "later")
	number := choice(t, docker, dir, "Go back to .* with MongoDB 8")
	out, err := runWizard(t, docker, nil, dir, number, "y")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	contains(t, out, "will only be in")
	mongoIs(t, docker, dir, "8", "8.3", "8.3")
	sameConfiguration(t, config, configuration(t, dir))
	found := 0
	for _, saved := range backups(t, dir) {
		if data, _ := os.ReadFile(filepath.Join(saved, "mail", "new")); string(data) == "later" {
			found++
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "mail", "new")); err == nil || found != 1 {
		t.Errorf("new mail is in %d saved directories, %v", found, err)
	}
	if choice(t, docker, dir, updateLabel) == "" {
		t.Error("the update can't be repeated")
	}
}

// A gostfix from before can't start with db/ of the new MongoDB.
func TestMongoUpdateAfterGostfixUpdate(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	source(t, buildB)
	if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix"), "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	docker.hook = func(command string) {
		if strings.Contains(command, " up ") {
			if s := stateOf(t, dir); s.Previous != nil && !s.Previous.AllData {
				t.Errorf("Previous = %+v at %q", s.Previous, command)
			}
		}
	}
	if out, err := updateMongoDB(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
	if s := stateOf(t, dir); s.Previous.Build != buildB || s.Previous.Mongo != "8" {
		t.Errorf("Previous = %+v", s.Previous)
	}
	source(t, buildC)
	docker.hook = nil
	if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix"), "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
}

type crash struct{}

// crashes runs the wizard until the command with this number, which isn't
// executed, like a power loss. It tells whether there was such a command.
func crashes(t *testing.T, docker *fakeDocker, number int, lines ...string) (crashed bool) {
	t.Helper()
	n := 0
	return crashesAt(t, docker, func(string) bool {
		n++
		return n > number
	}, lines...)
}

func crashesAt(t *testing.T, docker *fakeDocker, at func(command string) bool, lines ...string) (crashed bool) {
	t.Helper()
	docker.hook = func(command string) {
		if at(command) {
			panic(crash{})
		}
	}
	defer func() {
		docker.hook = nil
		if r := recover(); r != nil {
			if _, ok := r.(crash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	if out, err := runWizard(t, docker, nil, lines...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return false
}

// reboot is what happens before the next run: MongoDB still runs or it doesn't.
// What the interrupted run checked doesn't count any more.
func reboot(docker *fakeDocker, mongoRuns bool) {
	docker.commands = nil
	docker.mongo.checked, docker.mongo.read = false, false
	if !mongoRuns {
		docker.mongo.series = ""
	}
}

func TestMongoUpdateInterrupted(t *testing.T) {
	for _, tt := range []struct {
		way       string
		mongoRuns bool
	}{{finishLabel, true}, {finishLabel, false}, {"Go back to", true}, {"Go back to", false}} {
		way := tt.way
		finished := false
		resumed := 0
		for number := 0; !finished; number++ {
			dir, docker := existingMongo(t, "7.0", "8.3", "7.0")
			update := choice(t, docker, dir, updateLabel)
			if !crashes(t, docker, number, dir, update, "y") {
				finished = true
				continue
			}
			reboot(docker, tt.mongoRuns)
			next := choice(t, docker, dir, way)
			if next == "" { // nothing was changed yet, or it was finished already
				s := stateOf(t, dir)
				if s.Attempt != nil {
					t.Fatalf("command %d: %q isn't offered", number, way)
				}
				continue
			}
			if stateOf(t, dir).Attempt != nil && (choice(t, docker, dir, "Update gostfix") != "" || choice(t, docker, dir, "Restore") != "" || choice(t, docker, dir, "Change") != "") {
				t.Errorf("command %d: the checks can be skipped", number)
			}
			resumed++
			out, err := runWizard(t, docker, nil, dir, next, "y")
			if err != nil {
				t.Fatalf("command %d: %v\n%s", number, err, out)
			}
			if way == finishLabel {
				mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
				if s := stateOf(t, dir); s.Previous == nil || s.Previous.Mongo != "7.0" {
					t.Errorf("command %d: Previous = %+v", number, s.Previous)
				}
				if len(backups(t, dir)) != 1 {
					t.Errorf("command %d: backups = %q", number, backups(t, dir))
				}
			} else {
				mongoIs(t, docker, dir, "7.0", "7.0", "7.0")
			}
			if t.Failed() {
				t.Fatalf("interrupted before command %d", number)
			}
		}
		if resumed < 8 {
			t.Errorf("%s: only %d interruptions were tried", way, resumed)
		}
	}
}

// Someone may have started everything by hand after the interruption.
func TestMongoUpdateFinishesWithNewMail(t *testing.T) {
	for name, tt := range map[string]struct {
		at   string
		done bool
	}{
		"counts are compared": {"check-format", false},
		"only the start":      {"--force-recreate", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.3", "8.3")
			update := choice(t, docker, dir, updateLabel)
			if !crashesAt(t, docker, func(command string) bool {
				return strings.Contains(command, tt.at) && wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) == "9.0"
			}, dir, update, "y") {
				t.Fatal("not interrupted")
			}
			if s, err := wizard.LoadState(dir); err != nil || s.MongoUpdate == nil || s.MongoUpdate.Counts == nil || s.MongoUpdate.Done != tt.done {
				t.Fatalf("MongoUpdate = %+v", s.MongoUpdate)
			}
			reboot(docker, true)
			docker.stopped = false
			data, err := readMongoData(dir)
			if err != nil {
				t.Fatal(err)
			}
			data.Counts = maps.Clone(data.Counts)
			data.Counts["mb01"]++
			data.Counts["tokens"] = 1
			if err := writeMongoData(dir, data); err != nil {
				t.Fatal(err)
			}
			if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, finishLabel), "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			after, err := readMongoData(dir)
			if err != nil || after.Counts["mb01"] != 16 || after.FCV != "9.0" || len(docker.mongo.wrong) != 0 {
				t.Errorf("%+v, %v, wrong order: %q", after, err, docker.mongo.wrong)
			}
		})
	}
}

// Going back is never mistaken for an update that has to be finished.
func TestMongoGoBackInterrupted(t *testing.T) {
	t.Run("after the update", func(t *testing.T) { goBackInterrupted(t, "") })
	t.Run("of an unfinished update", func(t *testing.T) { goBackInterrupted(t, "setFeatureCompatibilityVersion: \"9.0\"") })
}

// goBackInterrupted goes back from an update that was interrupted at a command, or finished.
func goBackInterrupted(t *testing.T, at string) {
	t.Helper()
	finished := false
	repeated := 0
	for number := 0; !finished; number++ {
		dir, docker := existingMongo(t, "8", "8.3", "8.3")
		if at == "" {
			if out, err := updateMongoDB(t, docker, dir, "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		} else {
			update := choice(t, docker, dir, updateLabel)
			if !crashesAt(t, docker, func(command string) bool { return strings.Contains(command, at) }, dir, update, "y") {
				t.Fatal("not interrupted")
			}
			reboot(docker, true)
		}
		back := choice(t, docker, dir, "Go back to")
		if !crashes(t, docker, number, dir, back, "y") {
			finished = true
			continue
		}
		// Docker starts what wasn't stopped, so MongoDB runs if going back was finished.
		reboot(docker, number%2 == 0 || stateOf(t, dir).Attempt == nil)
		restored := wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) == "8"
		if finish := choice(t, docker, dir, finishLabel) != ""; finish != (at != "" && !restored) {
			t.Fatalf("command %d: finishing is offered: %v, the data was restored: %v", number, finish, restored)
		}
		data, err := readMongoData(dir)
		if err != nil {
			t.Fatal(err)
		}
		if data.FCV == "8.3" && stateOf(t, dir).Attempt != nil && choice(t, docker, dir, "Change") != "" {
			t.Errorf("command %d: the restored installation can be changed", number)
		}
		again := choice(t, docker, dir, "Go back to")
		if again == "" {
			mongoIs(t, docker, dir, "8", "8.3", "8.3")
			continue
		}
		repeated++
		if out, err := runWizard(t, docker, nil, dir, again, "y"); err != nil {
			t.Fatalf("command %d: %v\n%s", number, err, out)
		}
		mongoIs(t, docker, dir, "8", "8.3", "8.3")
	}
	if repeated < 4 {
		t.Errorf("only %d interruptions were tried", repeated)
	}
}

// Without a stored way back the new MongoDB must not touch the data.
func TestMongoUpdateNeedsStoredRecovery(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	update := choice(t, docker, dir, updateLabel)
	docker.hook = func(command string) {
		if strings.Contains(command, "/source") {
			state := filepath.Join(dir, "gostfixwizard.json")
			_ = os.Remove(state)
			_ = os.MkdirAll(filepath.Join(state, "x"), 0755)
		}
	}
	out, err := runWizard(t, docker, nil, dir, update, "y", "n")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	if docker.index(" up ") >= 0 || wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) != "8" {
		t.Errorf("the update went on: %q", docker.commands)
	}
	contains(t, err.Error(), firstBackup(t, dir))
}

// The wizard before this one didn't store the tag 8, its default.
func TestMongoStaysWithoutCompose(t *testing.T) {
	for _, tt := range []struct {
		name, label string
		update      bool
		compose     string // "" is missing
	}{
		{"restore", "Restore what is missing", false, ""},
		{"restore broken", "Restore what is missing", false, "services: [\n"},
		{"update gostfix", "Update gostfix", true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.2", "8.2")
			editState(t, dir, func(s map[string]any) { delete(s, "mongoTag") })
			path := filepath.Join(dir, "compose.yaml")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if tt.compose != "" {
				writeFile(t, path, tt.compose)
			}
			if tt.update {
				source(t, buildB)
			}
			if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, tt.label), "y", "n"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			mongoIs(t, docker, dir, "8", "8.2", "8.2")
		})
	}
}

// 8 is only a guess if both files are lost. The user can correct it.
func TestMongoGuessIsCorrected(t *testing.T) {
	dir, docker := existingMongo(t, "9.0", "8.3", "9.0")
	for _, name := range []string{"compose.yaml", "gostfixwizard.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	restore := "(Restore what is missing|Update gostfix)"
	answers := append([]string{dir, choice(t, docker, dir, restore)}, firstRun(dir)[1:]...)
	// The root password isn't asked, but whether there are users.
	answers[slices.Index(answers, "alice@example.com")-1] = "n"
	out, err := runWizard(t, docker, nil, append(answers, "n")...)
	if err == nil {
		t.Fatalf("MongoDB 8 started with data of 9.0\n%s", out)
	}
	contains(t, out, "MongoDB 8 is assumed", "answer no when going back is offered", "Go back to")

	path := filepath.Join(dir, "compose.yaml")
	writeFile(t, path, strings.Replace(read(t, path), "image: mongo:8", "image: mongo:9.0", 1))
	if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, restore), "", "", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
}

// The tag of an alias can be read, but not changed.
func TestMongoUpdateOfUnusualCompose(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	path := filepath.Join(dir, "compose.yaml")
	writeFile(t, path, "x-image: &image mongo:8\n"+strings.Replace(read(t, path), "image: mongo:8", "image: *image", 1))
	parent := filepath.Dir(dir)
	before := snapshot(t, parent)
	number := choice(t, docker, dir, updateLabel)
	if number == "" {
		return
	}
	docker.commands = nil
	out, err := runWizard(t, docker, nil, dir, number, "y")
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("%v\n%s", err, out)
	}
	if snapshot(t, parent) != before || docker.stopped || docker.index("docker stop") >= 0 || docker.index("docker pull") >= 0 {
		t.Errorf("something happened: %q", docker.commands)
	}
}

func TestMongoUpdateAborted(t *testing.T) {
	for _, during := range []string{"docker pull", "check-format", "setFeatureCompatibilityVersion"} {
		t.Run(during, func(t *testing.T) {
			dir, docker := existingMongo(t, "8", "8.3", "8.3")
			update := choice(t, docker, dir, updateLabel)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			docker.broken = func(command string) bool {
				if during != "docker pull" && wizard.MongoTag([]byte(read(t, dir, "compose.yaml"))) != "9.0" || !strings.Contains(command, during) {
					return false
				}
				cancel()
				return true
			}
			var out strings.Builder
			in := strings.NewReader(strings.Join([]string{dir, update, "y", "y"}, "\n") + "\n")
			if err := run(ctx, []string{"-accessible", "-source", ".."}, in, &out, docker); !errors.Is(err, wizard.ErrAborted) {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if strings.Contains(out.String(), "with MongoDB 8?") {
				t.Error("asked after Ctrl+C")
			}
			docker.broken = nil
			if during == "docker pull" {
				mongoIs(t, docker, dir, "8", "8.3", "8.3")
				if len(backups(t, dir)) != 0 {
					t.Errorf("backups = %q", backups(t, dir))
				}
				return
			}
			contains(t, out.String(), "may not run", firstBackup(t, dir))
			reboot(docker, true)
			if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, finishLabel), "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			mongoIs(t, docker, dir, "9.0", "9.0", "9.0")
		})
	}
}

func TestMongoMountPoint(t *testing.T) {
	mountPoint = func(string) bool { return true }
	t.Cleanup(func() { mountPoint = wizard.MountPoint })
	dir, docker := existingMongo(t, "8", "8.3", "8.3")
	failMongo(t, docker, dir, "--wait mongo")
	out, err := updateMongoDB(t, docker, dir, "y")
	if err == nil {
		t.Fatalf("no error\n%s", out)
	}
	contains(t, out, "is a mount point")
	contains(t, err.Error(), "By hand", firstBackup(t, dir))
}

// With another image in the override a new tag in compose.yaml does nothing.
func TestMongoUpdateRefusesOverride(t *testing.T) {
	dir, docker := existingMongo(t, "8", "8.2", "8.2")
	number := choice(t, docker, dir, updateLabel)
	parent := filepath.Dir(dir)
	docker.mongoImage = "mongo:8.2"
	before := snapshot(t, parent)
	out, err := runWizard(t, docker, nil, dir, number, "y")
	if !errors.Is(err, wizard.ErrOtherImage) || !strings.Contains(err.Error(), "Nothing was changed") || !strings.Contains(err.Error(), "mongo:8.2") {
		t.Errorf("%v\n%s", err, out)
	}
	if after := snapshot(t, parent); after != before || docker.stopped || len(docker.mongo.pulled) != 0 {
		t.Errorf("something happened: %q", docker.commands)
	}
}
