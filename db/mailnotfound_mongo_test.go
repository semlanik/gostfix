package db

import (
	"errors"
	"testing"

	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestMailNotFound(t *testing.T) {
	c := newCryptTest(t)
	c.deliver(cryptUser, 1)
	stored := c.mails(cryptUser)
	if len(stored) != 1 {
		t.Fatalf("got %d stored mails, want 1", len(stored))
	}
	id := stored[0].ID.Hex()
	if err := c.s.AddUser("dave@example.com", "another password", "Dave"); err != nil {
		t.Fatal(err)
	}

	notFound := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, common.ErrMailNotFound) {
			t.Errorf("error = %v, want common.ErrMailNotFound", err)
		}
	}
	tests := []struct {
		name string
		user string
		id   string
	}{
		{"new id", cryptUser, bson.NewObjectID().Hex()},
		{"invalid id", cryptUser, "no-hex"},
		{"empty id", cryptUser, ""},
		{"another user", "dave@example.com", id},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("ReadMail/"+tc.id, func(t *testing.T) {
				_, err := c.s.ReadMail(tc.user, tc.id, nil)
				notFound(t, err)
			})
			t.Run("SetRead/"+tc.id, func(t *testing.T) {
				notFound(t, c.s.SetRead(tc.user, tc.id, true))
			})
			t.Run("UpdateMail/"+tc.id, func(t *testing.T) {
				notFound(t, c.s.UpdateMail(tc.user, tc.id, &map[string]any{"trash": true}))
			})
			t.Run("DeleteMail/"+tc.id, func(t *testing.T) {
				notFound(t, c.s.DeleteMail(tc.user, tc.id))
			})
		})
	}

	// Failed operations must not change the mail of the real user.
	mail, err := c.s.ReadMail(cryptUser, id, nil)
	if err != nil {
		t.Fatalf("ReadMail after failed operations: %v", err)
	}
	if mail.Trash {
		t.Error("mail was moved to trash by a failed operation")
	}
	if mail.Read {
		t.Error("mail was marked read by a failed operation")
	}

	t.Run("DeleteMail outside of the trash/"+id, func(t *testing.T) {
		if err := c.s.DeleteMail(cryptUser, id); !errors.Is(err, common.ErrMailNotInTrash) {
			t.Errorf("err = %v", err)
		}
		if _, err := c.s.ReadMail(cryptUser, id, nil); err != nil {
			t.Errorf("the mail is gone: %v", err)
		}
	})

	t.Run("SetRead/"+id, func(t *testing.T) {
		for i := 0; i < 2; i++ {
			if err := c.s.SetRead(cryptUser, id, true); err != nil {
				t.Fatalf("SetRead call %d: %v", i+1, err)
			}
			mail, err := c.s.ReadMail(cryptUser, id, nil)
			if err != nil {
				t.Fatalf("ReadMail after SetRead call %d: %v", i+1, err)
			}
			if !mail.Read {
				t.Fatalf("mail is not read after SetRead call %d", i+1)
			}
		}
	})

	t.Run("UpdateMail/"+id, func(t *testing.T) {
		update := &map[string]any{"trash": true}
		for i := 0; i < 2; i++ {
			if err := c.s.UpdateMail(cryptUser, id, update); err != nil {
				t.Fatalf("UpdateMail call %d: %v", i+1, err)
			}
			mail, err := c.s.ReadMail(cryptUser, id, nil)
			if err != nil {
				t.Fatalf("ReadMail after UpdateMail call %d: %v", i+1, err)
			}
			if !mail.Trash {
				t.Fatalf("mail is not in trash after UpdateMail call %d", i+1)
			}
		}
	})

	t.Run("DeleteMail/"+id, func(t *testing.T) {
		if err := c.s.DeleteMail(cryptUser, id); err != nil {
			t.Fatalf("first DeleteMail: %v", err)
		}
		notFound(t, c.s.DeleteMail(cryptUser, id))
	})
}
