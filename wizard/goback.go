package wizard

import (
	"context"
	"path/filepath"
	"strings"
	"time"
)

// Who made an installation.
const (
	OriginWizard = "wizard"
	OriginHand   = "hand"
)

// Recovery is an installation that the wizard can go back to.
type Recovery struct {
	Build   Build  `json:"build"`
	ImageID string `json:"imageId,omitempty"`
	Backup  string `json:"backup"`
	// AllData is set if the data was converted or belongs to another database
	// since the backup: files and database have to go back together.
	AllData bool `json:"allData,omitempty"`
	// Stopped is when the containers had stopped for the backup. The name of the
	// backup has an earlier time: the image is built in between.
	Stopped time.Time `json:"stopped,omitzero"`
	// External is set if the external database of the backup was used since.
	External bool `json:"external,omitempty"`
	// Mongo is the image tag of MongoDB before it was updated, "" if it wasn't.
	Mongo string `json:"mongo,omitempty"`
	// GoingBack is set once the data was replaced by the backup: going back can
	// only be repeated then.
	GoingBack bool `json:"goingBack,omitempty"`
	// Origin is OriginWizard or OriginHand. Older versions didn't store it.
	Origin string `json:"origin,omitempty"`
	// Image is the name of the image in the compose.yaml of the backup, if it
	// isn't the one of the wizard.
	Image string `json:"image,omitempty"`
}

// Name is the version, for questions and messages.
func (r Recovery) Name() string {
	name := "the version before"
	if r.Build.Version != "" {
		name = r.Build.String()
	}
	if r.Mongo != "" {
		name += " with MongoDB " + r.Mongo
	}
	return name
}

// BackupState returns the answers of the backup, as far as they are known.
func (r Recovery) BackupState() Options {
	o, err := LoadState(r.Backup)
	if err != nil {
		o = RecoverOptions(r.Backup)
	}
	return o
}

// NeedsDatabase tells that the external database of the backup was used since,
// so the user has to restore it too.
func (r Recovery) NeedsDatabase() bool {
	return r.AllData && r.External && r.BackupState().Mongo.Mode == MongoExternal
}

// Recovery returns where the installation can go back to, or nil.
func (o Options) Recovery(ctx context.Context, r Runner) *Recovery {
	for _, recovery := range []*Recovery{o.Attempt, o.Previous} {
		if recovery == nil || recovery.ImageID == "" || !exists(recovery.Backup) {
			continue
		}
		if id, err := ImageID(ctx, r, recovery.ImageID); err == nil && id != "" {
			return recovery
		}
	}
	return nil
}

// SameDatabase tells whether both use the same database.
func (o Options) SameDatabase(other Options) bool {
	if o.Mongo.Mode != other.Mongo.Mode {
		return false
	}
	if o.Mongo.Mode != MongoExternal {
		return true
	}
	host, port, _ := o.mongoAddress() // localhost has several names
	otherHost, otherPort, _ := other.mongoAddress()
	return strings.EqualFold(host, otherHost) && port == otherPort
}

// BeginAttempt remembers the installation that is about to be changed, unless an
// earlier attempt hasn't finished: then only the installation before it worked.
// Whoever changes it doesn't go back anymore, so an interrupted restore is over.
func (o *Options) BeginAttempt(r Recovery) {
	o.Restoring = false
	if o.Attempt == nil {
		o.Attempt = &r
	}
}

// FinishAttempt is called when the new deployment works. It tells whether the
// attempt became Previous, because the image of gostfix or MongoDB is another one.
func (o *Options) FinishAttempt(build Build, imageID string) bool {
	attempt := o.Attempt
	o.Attempt, o.MongoUpdate, o.Installed, o.Connected = nil, nil, &build, false
	if attempt == nil || attempt.ImageID == "" || attempt.ImageID == imageID && attempt.Mongo == "" {
		return false
	}
	o.Previous = attempt
	return true
}

// MarkUsed updates the recovery points before a server is started with o: it
// may convert the data, use another database, or write to the external one of
// the backup.
func (o *Options) MarkUsed() {
	mark := func(r *Recovery) *Recovery {
		if r == nil {
			return nil
		}
		marked := *r // other copies of the options share it
		backup, err := LoadState(r.Backup)
		if exists(r.Backup) && !exists(filepath.Join(r.Backup, stateFile)) {
			backup, err = RecoverOptions(r.Backup), nil
		}
		same := err == nil && o.SameDatabase(backup)
		if err != nil || o.Migrate || o.MongoUpdate != nil || !same {
			marked.AllData = true
		}
		if err != nil || same && o.Mongo.Mode == MongoExternal {
			marked.External = true
		}
		return &marked
	}
	o.Attempt, o.Previous = mark(o.Attempt), mark(o.Previous)
}

// RestoredState returns the state after going back from o to the installation
// whose state is backup, attempt tells that it was o.Attempt.
func (o Options) RestoredState(backup Options, attempt bool) Options {
	known := backup.Previous
	backup.Attempt, backup.Previous, backup.MongoUpdate, backup.Restoring = nil, nil, nil, false
	// What happened to the data of an older version since then is only known
	// if the update didn't succeed.
	if attempt && o.Previous != nil {
		previous := *o.Previous
		if known != nil && known.ImageID == previous.ImageID && known.Backup == previous.Backup {
			previous.AllData = known.AllData // files and database are those of the backup again
		}
		backup.Previous = &previous
	}
	return backup
}
