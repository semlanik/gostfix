package db

import (
	"context"
	"log"
	"time"

	"gostfix/common"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// syncInterval is how long the map of postfix may differ from the database.
const syncInterval = time.Minute

// receiveOnly is the field of the collection emails with the addresses that can't
// send. Without it all can.
const receiveOnly = "receiveOnly"

// senderLogins returns the login that may send with each address, NoSender if
// nobody may.
func (s *Storage) senderLogins(ctx context.Context) (map[string]string, error) {
	cur, err := s.emailsCollection.Find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	var users []struct {
		User        string
		Email       []string
		ReceiveOnly []string `bson:"receiveOnly"`
	}
	if err := cur.All(ctx, &users); err != nil {
		return nil, err
	}
	logins := map[string]string{}
	for _, u := range users {
		for _, email := range u.Email {
			logins[email] = u.User
		}
		for _, email := range u.ReceiveOnly {
			if logins[email] == u.User {
				logins[email] = vmailbox.NoSender
			}
		}
	}
	return logins, nil
}

// SyncAddresses makes the map of postfix the same as the database, and tells how
// many entries were wrong.
func (s *Storage) SyncAddresses(ctx context.Context) (corrected int, err error) {
	if s.vmailbox == nil {
		return 0, nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.vmailbox.Sync(func() (map[string]string, error) { return s.senderLogins(ctx) })
}

// RunAddressSync corrects the map of postfix until ctx is done: somebody may have
// changed the map or the database, or a change of the map has failed.
func (s *Storage) RunAddressSync(ctx context.Context) {
	for last := ""; ; {
		last = s.compareAddresses(ctx, last)
		select {
		case <-time.After(syncInterval):
		case <-ctx.Done():
			return
		}
	}
}

// compareAddresses logs what SyncAddresses did. An error is only logged if it isn't
// the last one, and returned as the next last one.
func (s *Storage) compareAddresses(ctx context.Context, last string) string {
	corrected, err := s.SyncAddresses(ctx)
	if ctx.Err() != nil {
		return last
	}
	if corrected > 0 {
		log.Printf("Postfix had %d wrong entries in its map of addresses, they are corrected", corrected)
	}
	if err == nil {
		return ""
	}
	if err.Error() != last {
		log.Printf("Unable to compare the addresses of postfix with the database: %v", err)
	}
	return err.Error()
}

// ReceiveOnly returns the addresses of the user that can't send.
func (s *Storage) ReceiveOnly(user string) ([]string, error) {
	var result struct {
		ReceiveOnly []string `bson:"receiveOnly"`
	}
	err := s.emailsCollection.FindOne(context.Background(), bson.M{"user": user}).Decode(&result)
	return result.ReceiveOnly, err
}

// SetSending allows or forbids to send with an address of the user.
func (s *Storage) SetSending(user, email string, on bool) error {
	change := "$addToSet"
	if on {
		change = "$pull"
	}
	result, err := s.emailsCollection.UpdateOne(context.Background(),
		bson.M{"user": user, "email": email}, bson.M{change: bson.M{receiveOnly: email}})
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return common.ErrUnknownMailbox
	}
	s.syncAfterChange()
	return nil
}

// syncAfterChange reads the database again instead of writing one entry: after two
// quick changes the map could keep the older one. The change itself is stored, and
// RunAddressSync tries again.
func (s *Storage) syncAfterChange() {
	if _, err := s.SyncAddresses(context.Background()); err != nil {
		log.Printf("Postfix doesn't know a changed address yet: %v", err)
	}
}
