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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gostfix/internal/build"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Data is everything that has a format. Database and files can get separated,
// so both have their own marker.
type Data struct {
	DB          *mongo.Database
	MailDir     string // empty: only the database
	Attachments string
}

var (
	ErrNewerFormat = errors.New("the data was written by a newer gostfix")
	ErrOlderFormat = errors.New("the data was written by an older gostfix and has to be migrated")
	ErrMigrating   = errors.New("the migration of the data was interrupted")
)

// migration changes the data from one format to the next. It has to be
// repeatable, and to accept data that it converted before in either place.
type migration func(ctx context.Context, d Data) error

// migrations[i] changes format i+1 to i+2.
var migrations = [build.DataFormat - 1]migration{
	// Mailboxes can be encrypted. Nothing has to be changed, but an older gostfix
	// would show encrypted mails without texts and store new ones readable.
	func(context.Context, Data) error { return nil },
	migrateTrash,
	migrateSpam,
}

// marker is stored in every place.
type marker struct {
	Format    int `json:"format" bson:"format"`
	Migrating int `json:"migrating,omitempty" bson:"migrating"` // target of a migration that hasn't finished
}

// place is where data with a format is stored.
type place interface {
	name() string
	// read returns format 1 if there is data without a marker, and the zero
	// marker if there is neither.
	read(ctx context.Context) (marker, error)
	write(ctx context.Context, m marker) error
}

type databasePlace struct{ db *mongo.Database }

type filePlace struct{ mailDir, attachments string }

func (d Data) places() []place {
	places := []place{databasePlace{d.DB}}
	if d.MailDir != "" {
		places = append(places, filePlace{d.MailDir, d.Attachments})
	}
	return places
}

// CheckFormat returns nil if this gostfix can use the data.
func CheckFormat(ctx context.Context, d Data) error {
	return checkPlaces(ctx, d.places(), build.DataFormat, false)
}

// CheckFormatIs checks for another format than the one of this gostfix.
func CheckFormatIs(ctx context.Context, d Data, want int) error {
	return checkPlaces(ctx, d.places(), want, false)
}

// InitFormat is CheckFormat that also marks empty places.
func InitFormat(ctx context.Context, d Data) error {
	return checkPlaces(ctx, d.places(), build.DataFormat, true)
}

// Migrate changes the data to the format of this gostfix. Nothing else may use it.
func Migrate(ctx context.Context, d Data) (from, to int, err error) {
	return migratePlaces(ctx, d.places(), d, migrations[:])
}

// readMarkers returns the markers of all places, and an error if one is newer
// than current.
func readMarkers(ctx context.Context, places []place, current int) ([]marker, error) {
	markers := make([]marker, len(places))
	for i, p := range places {
		m, err := p.read(ctx)
		if err != nil {
			return nil, fmt.Errorf("format of the %s: %w", p.name(), err)
		}
		markers[i] = m
	}
	for i, m := range markers {
		if newest := max(m.Format, m.Migrating); newest > current {
			return nil, formatError(places[i], ErrNewerFormat, newest, current)
		}
	}
	return markers, nil
}

func formatError(p place, err error, found, current int) error {
	return fmt.Errorf("%w: the %s has format %d, this needs %d", err, p.name(), found, current)
}

func checkPlaces(ctx context.Context, places []place, current int, init bool) error {
	markers, err := readMarkers(ctx, places, current)
	if err != nil {
		return err
	}
	for i, m := range markers {
		if m.Migrating != 0 {
			return fmt.Errorf("%w: the %s was changed from format %d to %d, this needs %d", ErrMigrating, places[i].name(), m.Format, m.Migrating, current)
		}
	}
	for i, m := range markers {
		if m != (marker{}) && m.Format < current {
			return formatError(places[i], ErrOlderFormat, m.Format, current)
		}
	}
	if !init {
		return nil
	}
	return markEmpty(ctx, places, markers, current)
}

// markEmpty writes the markers of places without data.
func markEmpty(ctx context.Context, places []place, markers []marker, current int) error {
	for i, m := range markers {
		if m == (marker{}) {
			if err := writeMarker(ctx, places[i], marker{Format: current}); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeMarker(ctx context.Context, p place, m marker) error {
	if err := p.write(ctx, m); err != nil {
		return fmt.Errorf("format of the %s can't be written: %w", p.name(), err)
	}
	return nil
}

func migratePlaces(ctx context.Context, places []place, d Data, steps []migration) (from, to int, err error) {
	current := len(steps) + 1
	markers, err := readMarkers(ctx, places, current)
	if err != nil {
		return 0, 0, err
	}
	from = current
	for _, m := range markers {
		switch {
		case m == (marker{}):
		case m.Migrating != 0: // this step is repeated
			from = min(from, m.Format, max(m.Migrating-1, 1))
		default:
			from = min(from, m.Format)
		}
	}
	if from == current {
		return from, current, markEmpty(ctx, places, markers, current)
	}

	for i := range markers {
		if markers[i] == (marker{}) {
			markers[i].Format = current
		}
	}
	for next := from + 1; next <= current; next++ {
		// From here on no other gostfix may use the data, whatever happens.
		for i, p := range places {
			markers[i].Migrating = next
			if err := writeMarker(ctx, p, markers[i]); err != nil {
				return from, next - 1, err
			}
		}
		if err := steps[next-2](ctx, d); err != nil {
			return from, next - 1, fmt.Errorf("migration to format %d: %w", next, err)
		}
		for i, p := range places {
			markers[i] = marker{Format: max(markers[i].Format, next)}
			if err := writeMarker(ctx, p, markers[i]); err != nil {
				return from, next - 1, err
			}
		}
	}
	return from, current, nil
}

func (m marker) valid() error {
	if m.Format < 1 || m.Migrating < 0 {
		return fmt.Errorf("invalid marker: format %d, migrating %d", m.Format, m.Migrating)
	}
	return nil
}

const (
	metaCollection = "meta"
	formatID       = "format"
	formatFile     = "gostfix-format.json"
	formatTemp     = ".gostfix-format-"
)

func (p databasePlace) name() string { return "database" }

func (p databasePlace) read(ctx context.Context) (marker, error) {
	var m marker
	err := p.db.Collection(metaCollection).FindOne(ctx, bson.D{{Key: "_id", Value: formatID}}).Decode(&m)
	if err == nil {
		return m, m.valid()
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return marker{}, err
	}
	collections, err := p.db.ListCollectionNames(ctx, bson.D{})
	if err != nil || len(collections) == 0 {
		return marker{}, err
	}
	return marker{Format: 1}, nil
}

func (p databasePlace) write(ctx context.Context, m marker) error {
	_, err := p.db.Collection(metaCollection).UpdateOne(ctx, bson.D{{Key: "_id", Value: formatID}},
		bson.D{{Key: "$set", Value: m}}, options.UpdateOne().SetUpsert(true))
	return err
}

func (p filePlace) name() string { return "mail directory " + p.mailDir }

func (p filePlace) read(ctx context.Context) (marker, error) {
	path := filepath.Join(p.mailDir, formatFile)
	data, err := os.ReadFile(path)
	if err == nil {
		var m marker
		if err = json.Unmarshal(data, &m); err == nil {
			err = m.valid()
		}
		if err != nil {
			return marker{}, fmt.Errorf("%s: %w", path, err)
		}
		return m, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return marker{}, err
	}
	empty, err := p.empty()
	if err != nil || empty {
		return marker{}, err
	}
	return marker{Format: 1}, nil
}

// empty tells whether there is nothing but what the container prepares.
func (p filePlace) empty() (bool, error) {
	entries, err := os.ReadDir(p.mailDir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "vmailbox.lmdb", name == "vmailbox.lmdb-lock", strings.HasPrefix(name, formatTemp):
		case p.attachments != "" && filepath.Join(p.mailDir, name) == filepath.Clean(p.attachments):
		default:
			return false, nil
		}
	}
	if p.attachments == "" {
		return true, nil
	}
	attachments, err := os.ReadDir(p.attachments)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return len(attachments) == 0, err
}

func (p filePlace) write(ctx context.Context, m marker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(p.mailDir, formatTemp+"*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	// root may write it, the server reads it.
	err = errors.Join(err, tmp.Chmod(0644), tmp.Sync(), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(p.mailDir, formatFile))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	dir, err := os.Open(p.mailDir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (s *Storage) data() Data {
	return Data{DB: s.db, MailDir: s.vmailboxBase, Attachments: s.attachmentsPath}
}
