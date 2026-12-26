package mongotest

import (
	"context"
	"errors"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestResponses(t *testing.T) {
	ctx := context.Background()
	mt := New(t)
	mt.Run("in order", func(mt *T) {
		mt.AddMockResponses(CursorResponse("gostfix.a", bson.D{{Key: "n", Value: 1}}), CursorResponse("gostfix.a", bson.D{{Key: "n", Value: 2}}), CursorResponse("gostfix.a"))
		for want := 1; want <= 2; want++ {
			var got struct{ N int }
			if err := mt.DB.Collection("a").FindOne(ctx, bson.D{}).Decode(&got); err != nil || got.N != want {
				mt.Errorf("%d, %v, want %d", got.N, err, want)
			}
		}
		if err := mt.DB.Collection("a").FindOne(ctx, bson.D{}).Err(); !errors.Is(err, mongo.ErrNoDocuments) {
			mt.Errorf("no documents: %v", err)
		}
	})
	mt.Run("errors", func(mt *T) {
		mt.AddMockResponses(CommandErrorResponse(CommandError{Code: 91, Name: "ShutdownInProgress", Message: "stop", Labels: []string{"label"}}),
			WriteErrorsResponse(WriteError{Code: 11000, Message: "duplicate key"}))
		err := mt.DB.Collection("a").FindOne(ctx, bson.D{}).Err()
		if command := (mongo.CommandError{}); !errors.As(err, &command) || command.Code != 91 || command.Name != "ShutdownInProgress" || !command.HasErrorLabel("label") {
			mt.Errorf("command: %v", err)
		}
		if _, err := mt.DB.Collection("a").InsertOne(ctx, bson.D{}); !mongo.IsDuplicateKeyError(err) {
			mt.Errorf("write: %v", err)
		}
	})
}

func TestEvents(t *testing.T) {
	ctx := context.Background()
	use := func(mt *T) {
		mt.AddMockResponses(SuccessResponse(), CursorResponse("gostfix.a"))
		if _, err := mt.DB.Collection("a").InsertOne(ctx, bson.D{{Key: "x", Value: "y"}}); err != nil {
			mt.Fatal(err)
		}
		_ = mt.DB.Collection("a").FindOne(ctx, bson.D{})
	}
	mt := New(t)
	mt.Run("oldest first", func(mt *T) {
		use(mt)
		if e := mt.GetStartedEvent(); e == nil || e.CommandName != "insert" || e.Command.Lookup("documents", "0", "x").StringValue() != "y" {
			mt.Errorf("first: %v", e)
		}
		if e := mt.GetStartedEvent(); e == nil || e.CommandName != "find" {
			mt.Errorf("second: %v", e)
		}
		if e := mt.GetStartedEvent(); e != nil {
			mt.Errorf("third: %v", e)
		}
		use(mt)
		mt.ClearEvents()
		if e := mt.GetStartedEvent(); e != nil {
			mt.Errorf("cleared: %v", e)
		}
		mt.AddMockResponses(CursorResponse("gostfix.a", bson.D{{Key: "n", Value: 1}})) // is left over
	})
	mt.Run("nothing of the one before", func(mt *T) {
		if e := mt.GetStartedEvent(); e != nil {
			mt.Errorf("event: %v", e)
		}
		if err := mt.DB.Collection("a").FindOne(ctx, bson.D{}).Err(); err == nil || errors.Is(err, mongo.ErrNoDocuments) {
			mt.Errorf("response: %v", err)
		}
	})
	var seen []string
	given := options.Client().SetMonitor(&event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) { seen = append(seen, e.CommandName) }})
	mt.RunOpts("monitor of the caller", given, func(mt *T) {
		use(mt)
		if len(seen) != 2 || mt.GetStartedEvent() == nil {
			mt.Errorf("seen %v", seen)
		}
	})
}
