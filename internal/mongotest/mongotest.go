// Package mongotest answers the MongoDB driver with prepared responses, for tests
// without a server.
package mongotest

import (
	"context"
	"slices"
	"sync"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/drivertest"
)

// T is a test with a database that answers with the added responses, in order.
type T struct {
	*testing.T
	Client *mongo.Client
	DB     *mongo.Database

	mock *drivertest.MockDeployment

	lock   sync.Mutex // the code under test may use goroutines
	events []*event.CommandStartedEvent
}

// CommandError is an error of a whole command.
type CommandError struct {
	Code          int32
	Message, Name string
	Labels        []string
}

// WriteError is the error of one document.
type WriteError struct {
	Index, Code int
	Message     string
}

// New returns a T without a database, Run makes one for each subtest.
func New(t *testing.T) *T { return &T{T: t} }

// Run runs a subtest with a database of its own.
func (t *T) Run(name string, f func(*T)) { t.RunOpts(name, nil, f) }

// RunOpts is Run with options for the client. Its monitor is called, too.
func (t *T) RunOpts(name string, given *options.ClientOptions, f func(*T)) {
	t.T.Run(name, func(st *testing.T) {
		sub := &T{T: st, mock: drivertest.NewMockDeployment()}
		monitor := &event.CommandMonitor{}
		if given != nil && given.Monitor != nil {
			*monitor = *given.Monitor
		}
		started := monitor.Started
		monitor.Started = func(ctx context.Context, e *event.CommandStartedEvent) {
			sub.record(e)
			if started != nil {
				started(ctx, e)
			}
		}
		// A repeated command would take the response of the next one.
		own := options.Client().SetMonitor(monitor).SetRetryWrites(false).SetRetryReads(false)
		own.Deployment = sub.mock

		var err error
		if sub.Client, err = mongo.Connect(options.MergeClientOptions(given, own)); err != nil {
			st.Fatal(err)
		}
		// Before f: its own cleanups run first and still have the client.
		st.Cleanup(func() { _ = sub.Client.Disconnect(context.Background()) })
		sub.DB = sub.Client.Database("gostfix")
		f(sub)
	})
}

func (t *T) record(e *event.CommandStartedEvent) {
	saved := *e
	saved.Command = slices.Clone(e.Command) // the driver uses the buffer again
	t.lock.Lock()
	defer t.lock.Unlock()
	t.events = append(t.events, &saved)
}

// AddMockResponses adds the answers to the next commands.
func (t *T) AddMockResponses(responses ...bson.D) { t.mock.AddResponses(responses...) }

// GetStartedEvent returns the oldest command that wasn't returned yet, or nil.
func (t *T) GetStartedEvent() *event.CommandStartedEvent {
	t.lock.Lock()
	defer t.lock.Unlock()
	if len(t.events) == 0 {
		return nil
	}
	first := t.events[0]
	t.events = t.events[1:]
	return first
}

// ClearEvents forgets the commands until now.
func (t *T) ClearEvents() {
	t.lock.Lock()
	defer t.lock.Unlock()
	t.events = nil
}

// CursorResponse answers find, aggregate and the like with the documents.
func CursorResponse(ns string, batch ...bson.D) bson.D {
	documents := bson.A{} // never null, the driver wants an array
	for _, document := range batch {
		documents = append(documents, document)
	}
	return SuccessResponse(bson.E{Key: "cursor", Value: bson.D{
		{Key: "id", Value: int64(0)}, {Key: "ns", Value: ns}, {Key: "firstBatch", Value: documents},
	}})
}

// SuccessResponse answers a command that worked.
func SuccessResponse(elems ...bson.E) bson.D {
	return append(bson.D{{Key: "ok", Value: 1}}, elems...)
}

// CommandErrorResponse answers a command that failed.
func CommandErrorResponse(e CommandError) bson.D {
	response := bson.D{{Key: "ok", Value: 0}, {Key: "code", Value: e.Code}, {Key: "errmsg", Value: e.Message}, {Key: "codeName", Value: e.Name}}
	if len(e.Labels) > 0 {
		response = append(response, bson.E{Key: "errorLabels", Value: e.Labels})
	}
	return response
}

// WriteErrorsResponse answers a write that refused documents.
func WriteErrorsResponse(errs ...WriteError) bson.D {
	list := bson.A{}
	for _, e := range errs {
		list = append(list, bson.D{{Key: "index", Value: e.Index}, {Key: "code", Value: e.Code}, {Key: "errmsg", Value: e.Message}})
	}
	return SuccessResponse(bson.E{Key: "writeErrors", Value: list})
}
