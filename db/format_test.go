/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gostfix/common"
	"gostfix/internal/build"
	"gostfix/internal/mongotest"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// fakePlace records every write in a log that all places share.
type fakePlace struct {
	title string
	m     marker
	log   *[]string
	fail  string // the write that fails, like "db 1>2"
}

func (p *fakePlace) name() string                         { return p.title }
func (p *fakePlace) read(context.Context) (marker, error) { return p.m, nil }

func (p *fakePlace) write(_ context.Context, m marker) error {
	entry := fmt.Sprintf("%s %d", p.title, m.Format)
	if m.Migrating != 0 {
		entry += fmt.Sprintf(">%d", m.Migrating)
	}
	*p.log = append(*p.log, entry)
	if p.fail == entry {
		return errors.New("disk full")
	}
	p.m = m
	return nil
}

func fakePlaces(database, files marker) (*fakePlace, *fakePlace, *[]string) {
	log := &[]string{}
	return &fakePlace{title: "db", m: database, log: log}, &fakePlace{title: "files", m: files, log: log}, log
}

// anyOrder sorts the writes of each pair: both places are written in every
// phase, which one comes first doesn't matter.
func anyOrder(log []string) []string {
	sorted := append([]string(nil), log...)
	for i := 0; i+1 < len(sorted); i++ {
		if strings.HasPrefix(sorted[i], "step") || strings.HasPrefix(sorted[i+1], "step") {
			continue
		}
		slices.Sort(sorted[i : i+2])
		i++
	}
	return sorted
}

func TestCheckPlaces(t *testing.T) {
	for _, tt := range []struct {
		name            string
		database, files marker
		want            error
		in              string   // the error names the place
		init            []string // writes of init
	}{
		{"equal", marker{3, 0}, marker{3, 0}, nil, "", nil},
		{"both empty", marker{}, marker{}, nil, "", []string{"db 3", "files 3"}},
		{"new database for existing files", marker{}, marker{3, 0}, nil, "", []string{"db 3"}},
		{"new directory for an existing database", marker{3, 0}, marker{}, nil, "", []string{"files 3"}},
		{"newer database", marker{4, 0}, marker{3, 0}, ErrNewerFormat, "db", nil},
		{"newer files", marker{3, 0}, marker{4, 0}, ErrNewerFormat, "files", nil},
		{"newer files, empty database", marker{}, marker{4, 0}, ErrNewerFormat, "files", nil},
		{"migrating to a newer one", marker{3, 4}, marker{3, 0}, ErrNewerFormat, "db", nil},
		{"newer wins over older", marker{2, 0}, marker{4, 0}, ErrNewerFormat, "files", nil},
		{"newer wins over migrating", marker{2, 3}, marker{4, 0}, ErrNewerFormat, "files", nil},
		{"migrating database", marker{2, 3}, marker{3, 0}, ErrMigrating, "db", nil},
		{"migrating files", marker{3, 0}, marker{2, 3}, ErrMigrating, "files", nil},
		{"migrating again", marker{3, 3}, marker{3, 0}, ErrMigrating, "db", nil},
		{"migrating wins over older", marker{2, 0}, marker{2, 3}, ErrMigrating, "files", nil},
		{"older database", marker{2, 0}, marker{3, 0}, ErrOlderFormat, "db", nil},
		{"older files", marker{3, 0}, marker{1, 0}, ErrOlderFormat, "files", nil},
		{"older files, empty database", marker{}, marker{2, 0}, ErrOlderFormat, "files", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, init := range []bool{false, true} {
				a, b, log := fakePlaces(tt.database, tt.files)
				err := checkPlaces(context.Background(), []place{a, b}, 3, init)
				if !errors.Is(err, tt.want) || (err == nil) != (tt.want == nil) {
					t.Fatalf("init %v: error = %v, want %v", init, err, tt.want)
				}
				if err != nil && (!strings.Contains(err.Error(), tt.in) || !strings.Contains(err.Error(), "3")) {
					t.Errorf("the error has to name the place and the formats: %v", err)
				}
				var want []string
				if init {
					want = tt.init
				}
				if !reflect.DeepEqual(anyOrder(*log), want) {
					t.Errorf("init %v: writes = %q, want %q", init, *log, want)
				}
			}
		})
	}
}

func TestMigratePlaces(t *testing.T) {
	broken := errors.New("broken migration")
	for _, tt := range []struct {
		name            string
		database, files marker
		failStep        int    // the migration to this format fails
		failWrite       string // this write fails
		from            int
		want            []string // writes and migrations
		wantErr         error
	}{
		{name: "current", database: marker{3, 0}, files: marker{3, 0}, from: 3},
		{name: "both empty", from: 3, want: []string{"db 3", "files 3"}},
		{name: "one step", database: marker{2, 0}, files: marker{2, 0}, from: 2,
			want: []string{"db 2>3", "files 2>3", "step 3", "db 3", "files 3"}},
		{name: "two steps", database: marker{1, 0}, files: marker{1, 0}, from: 1,
			want: []string{"db 1>2", "files 1>2", "step 2", "db 2", "files 2", "db 2>3", "files 2>3", "step 3", "db 3", "files 3"}},
		{name: "older files", database: marker{3, 0}, files: marker{2, 0}, from: 2,
			want: []string{"db 3>3", "files 2>3", "step 3", "db 3", "files 3"}},
		{name: "much older database", database: marker{1, 0}, files: marker{3, 0}, from: 1,
			want: []string{"db 1>2", "files 3>2", "step 2", "db 2", "files 3", "db 2>3", "files 3>3", "step 3", "db 3", "files 3"}},
		{name: "empty files", database: marker{2, 0}, from: 2,
			want: []string{"db 2>3", "files 3>3", "step 3", "db 3", "files 3"}},
		{name: "interrupted", database: marker{2, 3}, files: marker{2, 0}, from: 2,
			want: []string{"db 2>3", "files 2>3", "step 3", "db 3", "files 3"}},
		{name: "interrupted at the end", database: marker{3, 0}, files: marker{3, 3}, from: 2,
			want: []string{"db 3>3", "files 3>3", "step 3", "db 3", "files 3"}},
		{name: "failed", database: marker{2, 0}, files: marker{2, 0}, failStep: 3, from: 2,
			want: []string{"db 2>3", "files 2>3", "step 3"}, wantErr: broken},
		{name: "marker of the files can't be written", database: marker{2, 0}, files: marker{2, 0}, failWrite: "files 2>3", from: 2,
			wantErr: errAny},
		{name: "newer database", database: marker{4, 0}, files: marker{1, 0}, wantErr: ErrNewerFormat},
		{name: "newer files", database: marker{1, 0}, files: marker{4, 0}, wantErr: ErrNewerFormat},
		{name: "newer files, empty database", files: marker{4, 0}, wantErr: ErrNewerFormat},
		{name: "migrating to a newer one", database: marker{1, 0}, files: marker{3, 4}, wantErr: ErrNewerFormat},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b, log := fakePlaces(tt.database, tt.files)
			b.fail = tt.failWrite
			step := func(to int) migration {
				return func(context.Context, Data) error {
					*log = append(*log, fmt.Sprint("step ", to))
					if to == tt.failStep {
						return broken
					}
					return nil
				}
			}
			from, to, err := migratePlaces(context.Background(), []place{a, b}, Data{}, []migration{step(2), step(3)})
			if tt.wantErr == nil && (err != nil || from != tt.from || to != 3) {
				t.Fatalf("from %d to %d, %v", from, to, err)
			}
			if tt.wantErr != nil && (err == nil || tt.wantErr != errAny && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.failWrite != "" {
				// The other marker may be written before or not at all.
				for _, entry := range *log {
					if entry != "db 2>3" && entry != "files 2>3" {
						t.Errorf("%q without both markers", entry)
					}
				}
			} else if !reflect.DeepEqual(anyOrder(*log), tt.want) {
				t.Errorf("order = %q, want %q", *log, tt.want)
			}

			// Incompatible data stays recognizable, and a second run repairs it.
			if tt.wantErr != nil && !errors.Is(err, ErrNewerFormat) {
				if err := checkPlaces(context.Background(), []place{a, b}, 2, false); err == nil {
					t.Error("the older gostfix would use half migrated data")
				}
				b.fail = ""
				tt.failStep = 0
				if _, _, err := migratePlaces(context.Background(), []place{a, b}, Data{}, []migration{step(2), step(3)}); err != nil {
					t.Fatal(err)
				}
				if a.m != (marker{3, 0}) || b.m != (marker{3, 0}) {
					t.Errorf("after the repetition: %v, %v", a.m, b.m)
				}
			}
		})
	}
}

// errAny stands for an error without a type.
var errAny = errors.New("any")

// A migration that fails after changing data gets the same data again.
func TestMigrateRepeatsHalfConverted(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d := Data{DB: &mongo.Database{}, MailDir: dir, Attachments: filepath.Join(dir, "attachments")}
	database := &fakePlace{title: "db", m: marker{1, 0}, log: &[]string{}}
	files := filePlace{d.MailDir, d.Attachments}
	records := map[string]string{"a": "1", "b": "1"} // of the database
	mailboxes := []string{"alice", "bob"}
	for _, name := range mailboxes {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("1"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	broken := errors.New("disk full")
	var fail error
	convert := func(old, converted string) migration {
		return func(_ context.Context, got Data) error {
			if got != d {
				t.Errorf("the migration got %+v, want %+v", got, d)
			}
			for key, value := range records {
				if value != old && value != converted {
					t.Errorf("record %s is %q in the migration from %s to %s", key, value, old, converted)
				}
			}
			records["a"] = converted
			for i, name := range mailboxes {
				path := filepath.Join(got.MailDir, name)
				if value, err := os.ReadFile(path); err != nil || string(value) != old && string(value) != converted {
					t.Errorf("%s is %q, %v in the migration from %s to %s", name, value, err, old, converted)
				}
				if err := os.WriteFile(path, []byte(converted), 0600); err != nil {
					return err
				}
				if i == 0 && converted == "3" && fail != nil {
					return fail
				}
			}
			records["b"] = converted
			return nil
		}
	}
	content := func() string {
		text := records["a"] + records["b"]
		for _, name := range mailboxes {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			text += string(data)
		}
		return text
	}
	places := []place{database, files}
	steps := []migration{convert("1", "2"), convert("2", "3")}

	fail = broken
	for range 2 { // it may fail more than once
		if _, _, err := migratePlaces(ctx, places, d, steps); !errors.Is(err, broken) {
			t.Fatalf("error = %v", err)
		}
		if got := content(); got != "3232" {
			t.Fatalf("content = %s, the test needs half converted data", got)
		}
		if m, err := files.read(ctx); err != nil || m != (marker{2, 3}) || database.m != m {
			t.Errorf("markers = %v and %v, %v", database.m, m, err)
		}
		if err := checkPlaces(ctx, places, 3, false); !errors.Is(err, ErrMigrating) {
			t.Errorf("half converted data was accepted: %v", err)
		}
	}
	fail = nil
	if from, to, err := migratePlaces(ctx, places, d, steps); err != nil || from != 2 || to != 3 {
		t.Fatalf("from %d to %d, %v", from, to, err)
	}
	if got := content(); got != "3333" {
		t.Errorf("content = %s", got)
	}
	if m, err := files.read(ctx); err != nil || m != (marker{3, 0}) || database.m != m {
		t.Errorf("markers = %v and %v, %v", database.m, m, err)
	}
}

func TestFilePlace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	attachments := filepath.Join(dir, "attachments")
	p := filePlace{dir, attachments}
	markerFile := filepath.Join(dir, "gostfix-format.json")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want := func(want marker) {
		t.Helper()
		if got, err := p.read(ctx); err != nil || got != want {
			t.Errorf("marker = %v, %v, want %v", got, err, want)
		}
	}

	want(marker{})
	write(filepath.Join(dir, "vmailbox.lmdb"), "x")
	write(filepath.Join(dir, "vmailbox.lmdb-lock"), "x")
	if err := os.Mkdir(attachments, 0700); err != nil {
		t.Fatal(err)
	}
	want(marker{})
	write(filepath.Join(attachments, "a"), "x")
	want(marker{1, 0})
	if err := os.Remove(filepath.Join(attachments, "a")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "alice@example.com"), "")
	want(marker{1, 0})

	for _, m := range []marker{{2, 0}, {2, 3}, {3, 0}} {
		if err := p.write(ctx, m); err != nil {
			t.Fatal(err)
		}
		want(m)
		// root writes it, and every program has to read it.
		if info, err := os.Stat(markerFile); err != nil || info.Mode().Perm() != 0644 {
			t.Errorf("mode of the marker: %v, %v", info, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 5 {
		t.Errorf("temporary files are left: %v", entries)
	}

	for _, content := range []string{"", "{}", "x", `{"format": 0}`, `{"format": -1}`, `{"format": 2, "migrating": -1}`} {
		write(markerFile, content)
		if got, err := p.read(ctx); err == nil {
			t.Errorf("broken marker %q was read as %v", content, got)
		}
	}
	if err := os.Remove(markerFile); err != nil {
		t.Fatal(err)
	}

	missing := filePlace{filepath.Join(dir, "missing"), filepath.Join(dir, "missing", "attachments")}
	if m, err := missing.read(ctx); err == nil {
		t.Errorf("a missing directory was read as %v: it could be a wrong path", m)
	}
}

func TestDatabasePlace(t *testing.T) {
	ctx := context.Background()
	mt := mongotest.New(t)
	found := func(document bson.D) bson.D {
		return mongotest.CursorResponse("gostfix.meta", document)
	}
	none := mongotest.CursorResponse("gostfix.meta")

	mt.Run("marker", func(mt *mongotest.T) {
		mt.AddMockResponses(found(bson.D{{Key: "_id", Value: "format"}, {Key: "format", Value: 2}, {Key: "migrating", Value: 3}}))
		if m, err := (databasePlace{mt.DB}).read(ctx); err != nil || m != (marker{2, 3}) {
			mt.Errorf("marker = %v, %v", m, err)
		}
	})
	mt.Run("marker without migration", func(mt *mongotest.T) {
		mt.AddMockResponses(found(bson.D{{Key: "_id", Value: "format"}, {Key: "format", Value: 2}}))
		if m, err := (databasePlace{mt.DB}).read(ctx); err != nil || m != (marker{2, 0}) {
			mt.Errorf("marker = %v, %v", m, err)
		}
	})
	mt.Run("broken marker", func(mt *mongotest.T) {
		mt.AddMockResponses(found(bson.D{{Key: "_id", Value: "format"}}))
		if m, err := (databasePlace{mt.DB}).read(ctx); err == nil {
			mt.Errorf("marker = %v", m)
		}
	})
	mt.Run("data without marker", func(mt *mongotest.T) {
		mt.AddMockResponses(none, mongotest.CursorResponse("gostfix.$cmd.listCollections",
			bson.D{{Key: "name", Value: "users"}, {Key: "type", Value: "collection"}}))
		if m, err := (databasePlace{mt.DB}).read(ctx); err != nil || m != (marker{1, 0}) {
			mt.Errorf("marker = %v, %v", m, err)
		}
	})
	mt.Run("empty database", func(mt *mongotest.T) {
		mt.AddMockResponses(none, mongotest.CursorResponse("gostfix.$cmd.listCollections"))
		if m, err := (databasePlace{mt.DB}).read(ctx); err != nil || m != (marker{}) {
			mt.Errorf("marker = %v, %v", m, err)
		}
	})
	mt.Run("unreachable", func(mt *mongotest.T) {
		mt.AddMockResponses(mongotest.CommandErrorResponse(mongotest.CommandError{Code: 13, Name: "Unauthorized", Message: "no"}))
		if m, err := (databasePlace{mt.DB}).read(ctx); err == nil {
			mt.Errorf("marker = %v", m)
		}
	})
	mt.Run("write", func(mt *mongotest.T) {
		mt.AddMockResponses(mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}))
		if err := (databasePlace{mt.DB}).write(ctx, marker{2, 3}); err != nil {
			mt.Fatal(err)
		}
		event := mt.GetStartedEvent()
		if event == nil || event.CommandName != "update" {
			mt.Fatalf("event = %v", event)
		}
		command := event.Command.String()
		for _, want := range []string{`"update": "meta"`, `"_id": "format"`, `"upsert": true`, `"format": {"$numberInt":"2"}`, `"migrating": {"$numberInt":"3"}`} {
			if !strings.Contains(command, want) {
				mt.Errorf("%s misses %s", command, want)
			}
		}
	})
	mt.Run("failed write", func(mt *mongotest.T) {
		mt.AddMockResponses(mongotest.CommandErrorResponse(mongotest.CommandError{Code: 13, Name: "Unauthorized", Message: "no"}))
		if err := (databasePlace{mt.DB}).write(ctx, marker{2, 0}); err == nil {
			mt.Error("no error")
		}
	})
}

func TestDataPlaces(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("places", func(mt *mongotest.T) {
		all := Data{DB: mt.DB, MailDir: "/postfix", Attachments: "/postfix/attachments"}.places()
		if len(all) != 2 || all[0] != (databasePlace{mt.DB}) || all[1] != (filePlace{"/postfix", "/postfix/attachments"}) {
			mt.Errorf("places = %v", all)
		}
		if only := (Data{DB: mt.DB}).places(); len(only) != 1 {
			mt.Errorf("without directory: %v", only)
		}
	})
}

// The constructor must not touch data that it can't use.
func TestNewStorageRefusesFormat(t *testing.T) {
	mt := mongotest.New(t)
	for _, tt := range []struct {
		name string
		m    marker
		want error
	}{
		{"newer", marker{build.DataFormat + 1, 0}, ErrNewerFormat},
		{"migrating", marker{build.DataFormat, build.DataFormat}, ErrMigrating},
		{"migrating to a newer one", marker{build.DataFormat, build.DataFormat + 1}, ErrNewerFormat},
	} {
		mt.Run(tt.name, func(mt *mongotest.T) {
			mt.AddMockResponses(mongotest.CursorResponse("gostfix.meta",
				bson.D{{Key: "_id", Value: "format"}, {Key: "format", Value: tt.m.Format}, {Key: "migrating", Value: tt.m.Migrating}}))
			if _, err := NewStorageFromDatabase(mt.DB); !errors.Is(err, tt.want) {
				mt.Errorf("error = %v, want %v", err, tt.want)
			}
			for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
				switch event.CommandName {
				case "find", "listCollections":
				default:
					mt.Errorf("the database was changed: %v", event.Command)
				}
			}
		})
	}
}

func TestNewStorageRefusesFormatOfFiles(t *testing.T) {
	mt := mongotest.New(t)
	for _, tt := range []struct {
		name string
		m    marker
		want error
	}{
		{"newer", marker{build.DataFormat + 1, 0}, ErrNewerFormat},
		{"migrating", marker{build.DataFormat, build.DataFormat}, ErrMigrating},
	} {
		mt.Run(tt.name, func(mt *mongotest.T) {
			dir := mt.TempDir()
			attachments := filepath.Join(dir, "attachments")
			content := fmt.Sprintf(`{"format": %d, "migrating": %d}`, tt.m.Format, tt.m.Migrating)
			if err := os.WriteFile(filepath.Join(dir, "gostfix-format.json"), []byte(content), 0600); err != nil {
				mt.Fatal(err)
			}
			mt.AddMockResponses(mongotest.CursorResponse("gostfix.meta",
				bson.D{{Key: "_id", Value: "format"}, {Key: "format", Value: build.DataFormat}}))
			if _, err := NewStorageFromDatabase(mt.DB, WithVMailboxBase(dir), WithAttachmentsPath(attachments)); !errors.Is(err, tt.want) {
				mt.Errorf("error = %v, want %v", err, tt.want)
			}
			for event := mt.GetStartedEvent(); event != nil; event = mt.GetStartedEvent() {
				if event.CommandName != "find" && event.CommandName != "listCollections" {
					mt.Errorf("the database was changed: %v", event.Command)
				}
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				mt.Errorf("the directory was changed: %v", entries)
			}
		})
	}
}

// Every migration has to be repeatable, on data that it converted before.
// Add its data here together with the migration.
func TestMigrationsAreTested(t *testing.T) {
	if len(migrations) != 3 {
		t.Error("write a test that runs every migration twice, and after an interruption")
	}

	ctx := context.Background()
	// The mail is of the present kind, TestMigrateTrash and TestMigrateSpam have the old ones.
	database := mongoStorage(t, []storedMail{{ID: bson.NewObjectID(), Email: mongoTestUser, Mail: deliveredMail(), Folder: common.Inbox}}, func(bson.Raw) {}).db
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, mongoTestUser), []byte("mail"), 0600); err != nil {
		t.Fatal(err)
	}
	d := Data{DB: database, MailDir: dir, Attachments: filepath.Join(dir, "attachments")}
	mails := func() (documents []bson.M) {
		cur, err := database.Collection(qualifiedMailCollection(mongoTestUser)).Find(ctx, bson.M{})
		if err == nil {
			err = cur.All(ctx, &documents)
		}
		if err != nil || len(documents) != 1 {
			t.Fatalf("%d mails, %v", len(documents), err)
		}
		return documents
	}
	before := mails()

	if err := CheckFormat(ctx, d); !errors.Is(err, ErrOlderFormat) {
		t.Errorf("old data: %v", err)
	}
	steps := []struct {
		found marker // {}: as the run before left it
		from  int
	}{{marker{1, 2}, 1}, {marker{2, 3}, 2}, {marker{2, 0}, 2}, {marker{3, 4}, 3}, {marker{3, 0}, 3}, {marker{1, 0}, 1}, {marker{}, build.DataFormat}}
	for _, step := range steps {
		for _, p := range d.places() {
			if step.found == (marker{}) {
				break
			}
			if err := p.write(ctx, step.found); err != nil {
				t.Fatal(err)
			}
		}
		if err := CheckFormat(ctx, d); step.found.Migrating != 0 && !errors.Is(err, ErrMigrating) {
			t.Errorf("interrupted: %v", err)
		}
		if from, to, err := Migrate(ctx, d); err != nil || from != step.from || to != build.DataFormat {
			t.Errorf("%v: Migrate = %d, %d, %v, want from %d", step.found, from, to, err, step.from)
		}
		if err := CheckFormat(ctx, d); err != nil {
			t.Error(err)
		}
	}
	if !reflect.DeepEqual(before, mails()) {
		t.Error("the mails were changed")
	}
}

// A new database is marked by the first start, or the second one would take its
// users for data of an older gostfix.
func TestNewDatabaseStartsAgain(t *testing.T) {
	database := mongoStorage(t, nil, func(bson.Raw) {}).db
	if err := database.Drop(context.Background()); err != nil { // the test users
		t.Fatal(err)
	}
	dir := t.TempDir()
	open := func(opts ...StorageOption) *Storage {
		t.Helper()
		s, err := NewStorageFromDatabase(database, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// Like gostfixmanage, which doesn't know the directories, and then gostfix.
	if err := open().AddUser("new@example.com", "new-password", "New"); err != nil {
		t.Fatal(err)
	}
	server := []StorageOption{WithVMailboxBase(dir), WithAttachmentsPath(filepath.Join(dir, "attachments"))}
	open(server...)
	if err := os.WriteFile(filepath.Join(dir, "new@example.com"), []byte("mail"), 0600); err != nil {
		t.Fatal(err)
	}
	open(server...)
}
