package wizard

import "testing"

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
