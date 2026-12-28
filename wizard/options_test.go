package wizard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNeedsUser(t *testing.T) {
	o := testOptions(t)
	if !o.needsUser() {
		t.Error("a new installation needs the user")
	}
	o.MarkUserCreated()
	if o.needsUser() {
		t.Error("the user was created already")
	}
	other := o
	other.User.Email = "bob@example.com"
	if !other.needsUser() {
		t.Error("another user has to be created")
	}
	other = o
	other.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017}
	if !other.needsUser() {
		t.Error("another database doesn't have the user")
	}
}

func TestMarkConnected(t *testing.T) {
	external := func(host string) Options {
		return Options{Mongo: MongoOptions{Mode: MongoExternal, Host: host, Port: 27017}}
	}
	container := Options{Mongo: MongoOptions{Mode: MongoContainer}}
	one, other := external("db.example.net"), external("db2.example.net")
	fresh, known, inherited := container, one, container
	inherited.Connected = true
	fresh.Fresh = true
	known.Connected = true
	for name, tt := range map[string]struct {
		o      Options
		before *Options
		db     bool // db/ exists
		want   bool
	}{
		"new, external":                        {one, nil, false, true},
		"new, container":                       {container, nil, false, false},
		"new, container with a database":       {container, nil, true, true},
		"clean, the database moves away":       {fresh, nil, true, false},
		"the same":                             {one, &one, false, false},
		"the same, never used":                 {known, &one, false, true},
		"another one":                          {other, &one, false, true},
		"the same container":                   {container, &container, true, false},
		"back to the container of before":      {container, &one, true, true},
		"to a container without a database":    {container, &one, false, false},
		"from an unknown one to a new one":     {inherited, &known, false, false},
		"from the container to an external db": {one, &container, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			tt.o.DataDir = t.TempDir()
			if tt.db {
				if err := os.MkdirAll(filepath.Join(tt.o.DataDir, "db", "x"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tt.o.MarkConnected(tt.before); tt.o.Connected != tt.want {
				t.Errorf("Connected = %v", tt.o.Connected)
			}
		})
	}
}
