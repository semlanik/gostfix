package db

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/internal/mongotest"
	"gostfix/vmailbox"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type fakeMap struct {
	vmailbox.VMailboxUtil
	corrected int
	err       error
	syncs     int
	synced    chan struct{} // gets a value for each sync, if set
}

func (m *fakeMap) Sync(owners func() (map[string]string, error)) (int, error) {
	m.syncs++
	if m.synced != nil {
		m.synced <- struct{}{}
	}
	return m.corrected, m.err
}

func logged(f func()) string {
	var output bytes.Buffer
	log.SetOutput(&output)
	defer log.SetOutput(os.Stderr)
	f()
	return output.String()
}

func TestSyncWithoutMap(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("no vmailbox", func(mt *mongotest.T) {
		s := NewStorageForTesting(mt.DB)
		corrected, err := s.SyncAddresses(t.Context())
		if corrected != 0 || err != nil {
			t.Fatalf("SyncAddresses() = %d, %v; want 0, nil", corrected, err)
		}
	})
}

func TestCompareAddressesLog(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("log changes", func(mt *mongotest.T) {
		m := &fakeMap{}
		s := NewStorageForTesting(mt.DB, WithVMailbox(m))
		last := ""

		m.corrected = 2
		output := logged(func() { last = s.compareAddresses(t.Context(), last) })
		if !strings.Contains(output, "2 wrong entries") {
			t.Errorf("log = %q, want it to contain %q", output, "2 wrong entries")
		}
		if last != "" {
			t.Errorf("last = %q, want empty", last)
		}

		m.corrected = 0
		if output := logged(func() { last = s.compareAddresses(t.Context(), last) }); output != "" {
			t.Errorf("log = %q, want empty", output)
		}

		m.err = errors.New("disk full")
		output = logged(func() { last = s.compareAddresses(t.Context(), last) })
		if !strings.Contains(output, "disk full") {
			t.Errorf("log = %q, want it to contain %q", output, "disk full")
		}
		if last != "disk full" {
			t.Errorf("last = %q, want %q", last, "disk full")
		}

		output = logged(func() { last = s.compareAddresses(t.Context(), last) })
		if output != "" {
			t.Errorf("log = %q, want empty", output)
		}
		if last != "disk full" {
			t.Errorf("last = %q, want %q", last, "disk full")
		}

		m.err = errors.New("permission denied")
		output = logged(func() { last = s.compareAddresses(t.Context(), last) })
		if !strings.Contains(output, "permission denied") {
			t.Errorf("log = %q, want the other error in it", output)
		}
		if last != "permission denied" {
			t.Errorf("last = %q, want %q", last, "permission denied")
		}

		m.err = nil
		output = logged(func() { last = s.compareAddresses(t.Context(), last) })
		if output != "" {
			t.Errorf("log = %q, want empty", output)
		}
		if last != "" {
			t.Errorf("last = %q, want empty", last)
		}

		m.err = errors.New("disk full")
		output = logged(func() { last = s.compareAddresses(t.Context(), last) })
		if !strings.Contains(output, "disk full") {
			t.Errorf("log = %q, want it to contain %q", output, "disk full")
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		m.corrected = 1
		m.err = context.Canceled
		output = logged(func() { last = s.compareAddresses(ctx, last) })
		if output != "" {
			t.Errorf("log with cancelled context = %q, want empty", output)
		}
		if last != "disk full" {
			t.Errorf("last with cancelled context = %q, want %q", last, "disk full")
		}
	})
}

func TestRunAddressSync(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("at once and until the end", func(mt *mongotest.T) {
		m := &fakeMap{synced: make(chan struct{}, 1)}
		s := NewStorageForTesting(mt.DB, WithVMailbox(m))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			s.RunAddressSync(ctx)
			close(done)
		}()
		select {
		case <-m.synced:
		case <-time.After(5 * time.Second):
			t.Fatal("RunAddressSync did not sync at once")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RunAddressSync did not return within 5 seconds")
		}
		if m.syncs != 1 {
			t.Errorf("syncs = %d, want 1", m.syncs)
		}
	})
}

func TestSendingWithBrokenMap(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("sync error", func(mt *mongotest.T) {
		m := &fakeMap{err: errors.New("disk full")}
		s := NewStorageForTesting(mt.DB, WithVMailbox(m))

		var err error
		output := logged(func() {
			mt.AddMockResponses(mongotest.SuccessResponse(bson.E{Key: "n", Value: 1}))
			err = s.SetSending("alice@example.com", "alice@example.com", false)
		})
		if err != nil {
			t.Fatalf("SetSending() error = %v, want nil", err)
		}
		if !strings.Contains(output, "disk full") {
			t.Errorf("log = %q, want it to contain %q", output, "disk full")
		}

		mt.AddMockResponses(mongotest.SuccessResponse(bson.E{Key: "n", Value: 0}))
		syncs := m.syncs
		err = s.SetSending("alice@example.com", "alice@example.com", false)
		if !errors.Is(err, common.ErrUnknownMailbox) {
			t.Errorf("SetSending() error = %v, want common.ErrUnknownMailbox", err)
		}
		if m.syncs != syncs {
			t.Errorf("syncs grew from %d to %d after an unknown mailbox", syncs, m.syncs)
		}
	})
}

func TestReadEmailMapsLeavesMap(t *testing.T) {
	mt := mongotest.New(t)
	mt.Run("read email maps", func(mt *mongotest.T) {
		m := &fakeMap{}
		s := NewStorageForTesting(mt.DB, WithVMailbox(m), WithVMailboxBase("/spool"))
		mt.AddMockResponses(mongotest.CursorResponse("gostfix.emails", bson.D{
			{Key: "user", Value: "alice@example.com"},
			{Key: "email", Value: bson.A{"alice@example.com"}},
		}))

		result, err := s.ReadEmailMaps()
		if err != nil {
			t.Fatalf("ReadEmailMaps() error = %v", err)
		}
		if result["alice@example.com"] != "/spool/alice@example.com" {
			t.Errorf("ReadEmailMaps() = %v, want alice@example.com mapped to /spool/alice@example.com", result)
		}
		if m.syncs != 0 {
			t.Errorf("syncs = %d, want 0", m.syncs)
		}
	})
}
