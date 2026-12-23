package wizard

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMongoRecoveryName(t *testing.T) {
	for _, tt := range []struct {
		r    Recovery
		want string
	}{
		{Recovery{Build: oldBuild}, oldBuild.String()},
		{Recovery{Build: oldBuild, Mongo: "8"}, oldBuild.String() + " with MongoDB 8"},
		{Recovery{Mongo: "8"}, "the version before with MongoDB 8"},
	} {
		if got := tt.r.Name(); got != tt.want {
			t.Errorf("Name() = %q, want %q", got, tt.want)
		}
	}
}

// The gostfix image stays the same, nevertheless there is a way back.
func TestMongoRecoveryAfterFinish(t *testing.T) {
	o := testOptions(t)
	o.Previous = &Recovery{ImageID: "0", Backup: "/0"}
	r := Recovery{Build: oldBuild, ImageID: "A", Backup: "/a", AllData: true, Mongo: "8"}
	o.BeginAttempt(r)
	o.MongoUpdate = &MongoUpdate{Done: true}
	if !o.FinishAttempt(oldBuild, "A") || o.Attempt != nil || o.MongoUpdate != nil || o.Previous == nil || *o.Previous != r {
		t.Fatalf("after the update of MongoDB: %+v, %+v, %+v", o.Attempt, o.Previous, o.MongoUpdate)
	}
	o.BeginAttempt(Recovery{Build: oldBuild, ImageID: "A", Backup: "/b"})
	if o.FinishAttempt(oldBuild, "A") || *o.Previous != r {
		t.Errorf("a change of settings replaced the way back: %+v", o.Previous)
	}
}

func TestMongoRecoveryKeepsFields(t *testing.T) {
	o := testOptions(t)
	backup := testOptions(t)
	o.Attempt = &Recovery{ImageID: "A", Backup: backupOf(t, backup), AllData: true, Mongo: "8"}
	o.MongoUpdate = &MongoUpdate{Counts: map[string]int{"users": 1}}
	o.MarkUsed()
	if o.Attempt.Mongo != "8" || !o.Attempt.AllData {
		t.Errorf("MarkUsed lost it: %+v", *o.Attempt)
	}
	if got := o.RestoredState(backup, true); got.MongoUpdate != nil || got.Attempt != nil {
		t.Errorf("the restored data isn't being updated: %+v", got)
	}
}

func TestMongoState(t *testing.T) {
	o := testOptions(t)
	if err := os.MkdirAll(o.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	o.Previous = &Recovery{ImageID: "0", Backup: "/0"}
	save := func() string {
		if err := SaveState(o.DataDir, o); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(o.DataDir, stateFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if text := strings.ToLower(save()); strings.Contains(text, "mongoupdate") || strings.Contains(text, "goingback") {
		t.Errorf("unused fields are written:\n%s", text)
	}

	// No documents is something else than not counted.
	o.MongoUpdate = &MongoUpdate{Counts: map[string]int{}}
	o.Attempt = &Recovery{ImageID: "A", Backup: "/a", Mongo: "8", GoingBack: true}
	save()
	got, err := LoadState(o.DataDir)
	if err != nil || got.MongoUpdate == nil || got.MongoUpdate.Counts == nil || got.Attempt == nil || *got.Attempt != *o.Attempt {
		text, _ := json.Marshal(got)
		t.Errorf("loaded %s, %v", text, err)
	}
}

// mongoInstalled returns a healthy installation with another MongoDB image.
func mongoInstalled(t *testing.T, image string, change func(*Options)) Inspection {
	t.Helper()
	o := installed(t, change)
	path := filepath.Join(o.DataDir, composeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for n, line := range lines {
		if before, _, ok := strings.Cut(line, "image: mongo:"); ok {
			lines[n] = before + "image: " + image
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	i := inspect(t, o.DataDir)
	i.Versions = Versions{Checked: true, Installed: oldBuild, Source: oldBuild}
	return i
}

func TestMongoActions(t *testing.T) {
	recovery := &Recovery{Build: oldBuild, ImageID: "A", Backup: "/a", Mongo: "8", AllData: true}
	for _, tt := range []struct {
		name   string
		image  string
		change func(*Inspection)
		from   string // "" if it isn't offered
	}{
		{"8", "mongo:8", nil, "8"},
		{"8.0.4", "docker.io/library/mongo:8.0.4", nil, "8.0.4"},
		{"7.0", "mongo:7.0", nil, "7.0"},
		{"too old", "mongo:6.0", nil, ""},
		{"same", "mongo:9.0", nil, ""},
		{"same major version", "mongo:9", nil, ""},
		{"newer", "mongo:10.0", nil, ""},
		{"other image", "registry:5000/mongo:8", nil, ""},
		{"digest", "mongo:8@sha256:abc", nil, ""},
		{"gostfix can be updated too", "mongo:8", func(i *Inspection) { i.Versions.Source = newBuild }, "8"},
		{"problem", "mongo:8", func(i *Inspection) { i.problem("", "something") }, ""},
		{"lost answers", "mongo:8", func(i *Inspection) { i.StateOK = false }, ""},
		{"no Docker", "mongo:8", func(i *Inspection) { i.Locked = "no Docker" }, ""},
		{"blocked", "mongo:8", func(i *Inspection) { i.Blocked = "blocked" }, ""},
		{"nothing known", "mongo:8", func(i *Inspection) { i.Versions = Versions{} }, ""},
		{"older source", "mongo:8", func(i *Inspection) { i.Versions.Installed.Format = 99 }, ""},
		{"gostfix can't check the data", "mongo:8", func(i *Inspection) { i.Versions.Installed = Build{} }, ""},
		{"unfinished", "mongo:9.0", func(i *Inspection) {
			i.Options.Attempt, i.Options.MongoUpdate = recovery, &MongoUpdate{}
			i.AddVersions(i.Versions)
		}, "8"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			i := mongoInstalled(t, tt.image, nil)
			if len(i.Problems) != 0 {
				t.Fatalf("problems = %+v", i.Problems)
			}
			if tt.change != nil {
				tt.change(&i)
			}
			from, ok := i.CanUpdateMongo()
			if from != tt.from || ok != (tt.from != "") {
				t.Errorf("CanUpdateMongo() = %q, %v, want %q", from, ok, tt.from)
			}
			if offered := slices.Contains(i.Actions(), ActionUpdateMongo); offered != ok {
				t.Errorf("actions = %v", i.Actions())
			}
		})
	}
	t.Run("external", func(t *testing.T) {
		o := installed(t, external)
		i := inspect(t, o.DataDir)
		i.Versions = Versions{Checked: true, Installed: oldBuild, Source: oldBuild}
		if from, ok := i.CanUpdateMongo(); ok {
			t.Errorf("the server of the user can be updated from %q", from)
		}
	})
}

func TestMongoActionsUnfinished(t *testing.T) {
	recovery := Recovery{Build: oldBuild, ImageID: "A", Backup: "/a", Mongo: "8", AllData: true}
	goingBack := recovery
	goingBack.GoingBack = true
	other := Recovery{Build: oldBuild, ImageID: "A", Backup: "/a", AllData: true, GoingBack: true}
	for _, tt := range []struct {
		name    string
		attempt Recovery
		update  *MongoUpdate
		change  func(*Inspection)
		want    []Action
	}{
		{"update", recovery, &MongoUpdate{}, nil, []Action{ActionKeep, ActionUpdateMongo, ActionGoBack, ActionClean}},
		{"only the start is left", recovery, &MongoUpdate{Done: true}, nil, []Action{ActionKeep, ActionUpdateMongo, ActionGoBack, ActionClean}},
		{"with another source", recovery, &MongoUpdate{}, func(i *Inspection) { i.Versions.Source = newBuild }, []Action{ActionKeep, ActionUpdateMongo, ActionGoBack, ActionClean}},
		{"going back", goingBack, nil, nil, []Action{ActionKeep, ActionGoBack, ActionClean}},
		{"going back of a gostfix update, as before", other, nil, nil, []Action{ActionKeep, ActionRestore, ActionChange, ActionGoBack, ActionClean}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			i := mongoInstalled(t, "mongo:8", nil)
			i.Options.Attempt, i.Options.MongoUpdate = &tt.attempt, tt.update
			i.AddVersions(Versions{Checked: true, Installed: oldBuild, Source: oldBuild, Back: &tt.attempt})
			if tt.change != nil {
				tt.change(&i)
			}
			if got := i.Actions(); !slices.Equal(got, tt.want) {
				t.Errorf("actions = %v, want %v", got, tt.want)
			}
		})
	}
	t.Run("no image is explained", func(t *testing.T) {
		i := mongoInstalled(t, "mongo:8", nil)
		i.Options.Attempt, i.Options.MongoUpdate = &recovery, &MongoUpdate{}
		i.AddContainers(nil, false)
		i.AddVersions(Versions{Checked: true, Source: oldBuild})
		if got, want := i.Actions(), []Action{ActionKeep, ActionClean}; !slices.Equal(got, want) {
			t.Errorf("actions = %v, want %v", got, want)
		}
		if report := i.Report(); !strings.Contains(report, `cp -a /a `+i.Options.DataDir) || !strings.Contains(report, "docker compose down") || !strings.Contains(report, "MongoDB") {
			t.Errorf("the backup isn't named:\n%s", report)
		}
	})
}

func TestMongoNotes(t *testing.T) {
	for _, tt := range []struct {
		name, image string
		change      func(*Inspection)
		want        string
	}{
		{"possible", "mongo:8", nil, "can be updated"},
		{"problem", "mongo:8", func(i *Inspection) { i.problem("", "something") }, "repair"},
		{"old gostfix", "mongo:8", func(i *Inspection) { i.Versions.Installed = Build{} }, "Update gostfix first"},
		{"other image", "registry:5000/mongo:8", nil, "official image"},
		{"too old", "mongo:6.0", nil, "7.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			i := mongoInstalled(t, tt.image, nil)
			if tt.change != nil {
				tt.change(&i)
			}
			i.AddVersions(i.Versions)
			if report := i.Report(); !strings.Contains(report, "MongoDB") || !strings.Contains(report, tt.want) {
				t.Errorf("no %q in\n%s", tt.want, report)
			}
		})
	}
	i := mongoInstalled(t, "mongo:9.0", nil)
	if report := i.Report(); strings.Contains(report, "can be updated") {
		t.Errorf("nothing to update:\n%s", report)
	}
}

// The tag has to be known without compose.yaml, for its repair.
func TestMongoTagOfState(t *testing.T) {
	for _, tt := range []struct {
		name, state, compose string // tags, "" is missing
		database             bool
		mode                 MongoMode
		want                 string
	}{
		{"written now", "9.0", "", true, MongoContainer, "9.0"},
		{"written by the wizard before", "", "", true, MongoContainer, "8"},
		{"compose.yaml is right", "8", "9.0", true, MongoContainer, "9.0"},
		{"compose.yaml has an older one", "", "7.0", true, MongoContainer, "7.0"},
		{"patch release", "", "9.0.4", true, MongoContainer, "9.0"},
		{"later release", "", "9.5", true, MongoContainer, "9.5"},
		{"moving tag", "9", "", true, MongoContainer, "9"},
		{"external now, there was a container", "", "", true, MongoExternal, "8"},
		{"external, never a container", "", "", false, MongoExternal, "9.0"},
		{"no database", "", "", false, MongoContainer, "9.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := testOptions(t)
			if err := os.MkdirAll(filepath.Join(o.DataDir, "db"), 0700); err != nil {
				t.Fatal(err)
			}
			if tt.database {
				writeTestFile(t, filepath.Join(o.DataDir, "db", "WiredTiger"), "x")
			}
			if tt.compose != "" {
				writeTestFile(t, filepath.Join(o.DataDir, composeFile), "services:\n  mongo:\n    image: mongo:"+tt.compose+"\n")
			}
			state := `{"mongo":{"mode":"` + string(tt.mode) + `"}`
			if tt.state != "" {
				state += `,"mongoTag":"` + tt.state + `"`
			}
			writeTestFile(t, filepath.Join(o.DataDir, stateFile), state+"}")

			loaded, err := LoadState(o.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			loaded.Mongo.Mode = MongoContainer
			data, err := RenderCompose(loaded)
			if err != nil || MongoTag(data) != tt.want {
				t.Errorf("compose.yaml would have %q, %v, want %q", MongoTag(data), err, tt.want)
			}
			file, err := stateOf(loaded)
			if err != nil || !strings.Contains(string(file.Data), `"mongoTag": "`+tt.want+`"`) {
				t.Errorf("the state doesn't have %q: %v\n%s", tt.want, err, file.Data)
			}
		})
	}
	t.Run("everything is lost", func(t *testing.T) {
		o := installed(t, nil)
		for _, name := range []string{composeFile, stateFile} {
			if err := os.Remove(filepath.Join(o.DataDir, name)); err != nil {
				t.Fatal(err)
			}
		}
		i := inspect(t, o.DataDir)
		i.AddVersions(Versions{Checked: true, Installed: oldBuild, Source: oldBuild})
		if i.Options.MongoTag != "8" || !strings.Contains(i.Report(), "MongoDB 8 is assumed") || !strings.Contains(i.Report(), "for example mongo:9.0") || !strings.Contains(i.Report(), "repair the installation first") || strings.Contains(i.Report(), "official image") || strings.Contains(i.Report(), "installed and stays") {
			t.Errorf("tag = %q\n%s", i.Options.MongoTag, i.Report())
		}
	})
}

func TestStopMongo(t *testing.T) {
	r := &talkRunner{}
	if err := StopMongo(t.Context(), r, []string{"docker", "compose"}, talkOptions, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := []string{"docker", "compose", "--project-directory", talkOptions.DataDir, "stop", "-t", "60", "mongo"}; len(r.commands) != 1 || !slices.Equal(r.commands[0], want) {
		t.Errorf("commands = %q", r.commands)
	}
}
