package auth

import (
	"context"
	"crypto/rand"
	"os"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/crypto/bcrypt"

	"gostfix/config"
)

const (
	testUser     = "alice@example.com"
	testPassword = "password1"
)

// newSessions needs a MongoDB, the database is removed afterwards.
func newSessions(t *testing.T, expire time.Duration) *Authenticator {
	t.Helper()
	uri := os.Getenv("GOSTFIX_TEST_MONGODB")
	if uri == "" {
		t.Skip("GOSTFIX_TEST_MONGODB isn't set")
	}
	ctx := context.Background()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	database := client.Database("gostfix_test_" + rand.Text())
	t.Cleanup(func() {
		_ = database.Drop(ctx)
		_ = client.Disconnect(ctx)
	})
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuthenticatorFromDatabase(database, expire)
	if _, err := a.usersCollection.InsertOne(ctx, bson.M{"user": testUser, "password": string(hash)}); err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *Authenticator) login(t *testing.T) string {
	t.Helper()
	token, ok := a.Login(testUser, testPassword)
	if !ok {
		t.Fatal("no login")
	}
	return token
}

func (a *Authenticator) valid(t *testing.T, user, token string) bool {
	t.Helper()
	valid, err := a.Check(user, token)
	if err != nil {
		t.Error(err)
	}
	return valid
}

func (a *Authenticator) setExpire(t *testing.T, token string, expire time.Time) {
	t.Helper()
	result, err := a.tokensCollection.UpdateOne(context.Background(), bson.M{"token.token": token}, bson.M{"$set": bson.M{"token.$.expire": expire.Unix()}})
	if err != nil || result.MatchedCount != 1 {
		t.Fatalf("%+v, %v", result, err)
	}
}

func (a *Authenticator) expires(t *testing.T) map[string]int64 {
	t.Helper()
	var stored struct {
		Token []struct {
			Token  string
			Expire int64
		}
	}
	if err := a.tokensCollection.FindOne(context.Background(), bson.M{"user": testUser}).Decode(&stored); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]int64{}
	for _, token := range stored.Token {
		tokens[token.Token] = token.Expire
	}
	return tokens
}

func TestSessions(t *testing.T) {
	a := newSessions(t, time.Hour)
	first, second := a.login(t), a.login(t)
	if !a.valid(t, testUser, first) || !a.Verify(testUser, second) || a.Verify(testUser, "x") || a.valid(t, "bob@example.com", first) {
		t.Fatal("the sessions are wrong")
	}

	// Only Verify extends a session, and only its own.
	soon := time.Now().Add(time.Minute)
	a.setExpire(t, first, soon)
	a.setExpire(t, second, soon)
	a.valid(t, testUser, first)
	a.Verify(testUser, second)
	if got := a.expires(t); got[first] != soon.Unix() || got[second] < time.Now().Add(59*time.Minute).Unix() {
		t.Errorf("expires = %v", got)
	}

	// Another token that is valid doesn't help.
	a.setExpire(t, first, time.Now().Add(-time.Minute))
	if a.valid(t, testUser, first) || a.Verify(testUser, first) || !a.valid(t, testUser, second) {
		t.Error("the expired session is valid, or the other one isn't")
	}
	third := a.login(t)
	if got := a.expires(t); len(got) != 2 || got[first] != 0 {
		t.Errorf("the login leaves %v", got)
	}

	if err := a.LogoutOthers(testUser, second); err != nil || !a.valid(t, testUser, second) || a.valid(t, testUser, third) {
		t.Errorf("LogoutOthers: %v, %v", err, a.expires(t))
	}
	if err := a.Logout(testUser, second); err != nil || a.valid(t, testUser, second) {
		t.Errorf("Logout: %v", err)
	}
}

func TestSessionOfRemovedUser(t *testing.T) {
	a := newSessions(t, time.Hour)
	token := a.login(t)
	if _, err := a.usersCollection.DeleteOne(context.Background(), bson.M{"user": testUser}); err != nil {
		t.Fatal(err)
	}
	if a.Verify(testUser, token) || a.valid(t, testUser, token) {
		t.Error("the session of a removed user is valid")
	}
}

func TestSessionsWithoutEnd(t *testing.T) {
	a := newSessions(t, 0)
	token := a.login(t)
	a.setExpire(t, token, time.Now().Add(-time.Hour))
	a.login(t)
	if !a.Verify(testUser, token) {
		t.Error("the session ended")
	}
}

// The cleanup of one login must not remove the session of another one.
func TestLoginsAtTheSameTime(t *testing.T) {
	a := newSessions(t, time.Hour)
	tokens := make([]string, 30)
	var wg sync.WaitGroup
	for i := range tokens {
		wg.Go(func() { tokens[i], _ = a.Login(testUser, testPassword) })
	}
	wg.Wait()
	for i, token := range tokens {
		if !a.valid(t, testUser, token) {
			t.Errorf("session %d is lost", i)
		}
	}
}

// The time of an answer must not tell who has an account.
func TestCheckUserTakesTheSameTime(t *testing.T) {
	if cost, err := bcrypt.Cost(noUser()); err != nil || cost != bcrypt.DefaultCost {
		t.Errorf("cost = %d, %v", cost, err)
	}
	a := newSessions(t, time.Hour)
	hash := time.Hour // the shortest: other programs may delay some
	for range 5 {
		start := time.Now()
		_ = bcrypt.CompareHashAndPassword(noUser(), []byte(testPassword))
		hash = min(hash, time.Since(start))
	}
	start := time.Now()
	if a.CheckUser("bob@example.com", testPassword) == nil {
		t.Error("there is no such user")
	}
	if took := time.Since(start); took < hash/3 {
		t.Errorf("took %v, one comparison takes %v", took, hash)
	}
}

func TestCheckWithoutDatabase(t *testing.T) {
	a := newSessions(t, time.Hour)
	token := a.login(t)
	if err := a.db.Client().Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if valid, err := a.Check(testUser, token); valid || err == nil {
		t.Errorf("Check = %v, %v, want an error", valid, err)
	}
	if a.Verify(testUser, token) {
		t.Error("Verify must refuse")
	}
}

func TestNewAuthenticatorHasTimeout(t *testing.T) {
	a, err := NewAuthenticator(config.DatabaseConfig{Type: "mongodb", Internal: config.DatabaseServerConfig{Host: "127.0.0.1", Port: 1}}) // connects later
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Client().Disconnect(context.Background())
	if timeout := a.db.Client().Timeout(); timeout == nil || *timeout != time.Minute {
		t.Errorf("timeout = %v", timeout)
	}
}
