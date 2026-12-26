package db

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"
)

// The real error of a server that isn't there: conversions have to wait for it
// instead of giving up. No deadline here, it would be recognized by itself.
func TestUnavailableServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	client, err := mongo.Connect(options.Client().ApplyURI("mongodb://" + address).SetServerSelectionTimeout(100 * time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()

	_, err = NewStorageForTesting(client.Database("gostfix")).GetUserInfo("alice@example.com")
	var selection topology.ServerSelectionError
	if !errors.As(err, &selection) || !unavailable(err) {
		t.Errorf("unavailable = %v for %T: %v", unavailable(err), err, err)
	}

	if err := client.Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStorageForTesting(client.Database("gostfix")).GetUserInfo("alice@example.com"); !unavailable(err) {
		t.Errorf("after the end of the client: %v", err)
	}
}
