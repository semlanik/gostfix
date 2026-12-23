package wizard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// The secrets are read in the container, so they are in no command line.
const mongoLogin = `const fs = require("fs");
const read = name => fs.readFileSync("/run/secrets/" + name, "utf8").replace(/\n+$/, "");
const admin = db.getSiblingDB("admin");
admin.auth(read("dbuser"), read("dbpassword"));
`

const mongoRead = `const data = db.getSiblingDB("gostfix");
const counts = {};
data.getCollectionInfos({type: "collection"}).forEach(c => {
  if (!c.name.startsWith("system.")) counts[c.name] = data.getCollection(c.name).countDocuments();
});
const fcv = admin.runCommand({getParameter: 1, featureCompatibilityVersion: 1}).featureCompatibilityVersion.version;
print("gostfix-mongo:" + JSON.stringify({version: db.version(), fcv: fcv, counts: counts}));
`

const mongoRaise = `const result = admin.runCommand({setFeatureCompatibilityVersion: "%s", confirm: true});
if (result.ok !== 1) throw new Error(JSON.stringify(result));
`

// MongoStatus describes the MongoDB in the container.
type MongoStatus struct {
	Version string         `json:"version"`
	FCV     string         `json:"fcv"`    // feature compatibility version of the data
	Counts  map[string]int `json:"counts"` // documents of every collection
}

var mongoSeriesPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+`)
var mongoRaiseSeriesPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// Series is the part of the version that decides about compatibility: "8.3" of "8.3.18".
func (s MongoStatus) Series() string {
	return mongoSeriesPattern.FindString(s.Version)
}

func mongoCommand(compose []string, o Options, script string) []string {
	return composeCommand(compose, o, []string{
		"exec", "-T", "mongo", "mongosh", "--quiet", "--norc",
		"--host", "127.0.0.1", "--eval", script,
	})
}

// ReadMongo asks the running container.
func ReadMongo(ctx context.Context, r Runner, compose []string, o Options) (MongoStatus, error) {
	var status MongoStatus
	command := mongoCommand(compose, o, mongoLogin+mongoRead)
	var output bytes.Buffer
	if err := r.Run(ctx, strings.NewReader(""), &output, command[0], command[1:]...); err != nil {
		return status, fmt.Errorf("read MongoDB: %w: %s", err, strings.TrimSpace(output.String()))
	}

	var answer string
	for _, line := range strings.Split(output.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "gostfix-mongo:") {
			answer = strings.TrimSpace(strings.TrimPrefix(line, "gostfix-mongo:"))
			break
		}
	}
	if answer == "" {
		return status, fmt.Errorf("read MongoDB: no status in output: %s", strings.TrimSpace(output.String()))
	}
	if err := json.Unmarshal([]byte(answer), &status); err != nil {
		return MongoStatus{}, fmt.Errorf("decode MongoDB status: %w", err)
	}
	if status.Version == "" {
		return MongoStatus{}, fmt.Errorf("decode MongoDB status: empty version")
	}
	if status.FCV == "" {
		return MongoStatus{}, fmt.Errorf("decode MongoDB status: empty feature compatibility version")
	}
	if status.Counts == nil {
		return MongoStatus{}, fmt.Errorf("decode MongoDB status: nil counts")
	}
	return status, nil
}

// RaiseMongo makes the data belong to series. Older versions can't read it afterwards.
func RaiseMongo(ctx context.Context, r Runner, compose []string, o Options, series string, out io.Writer) error {
	if !mongoRaiseSeriesPattern.MatchString(series) {
		return fmt.Errorf("invalid MongoDB series %q", series)
	}
	title := fmt.Sprintf("Raise the compatibility version of the database to %s", series)
	return runStep(ctx, r, out, title, "", mongoCommand(compose, o, mongoLogin+fmt.Sprintf(mongoRaise, series)))
}

// PullMongo downloads an image, so that it is there when the server is stopped.
func PullMongo(ctx context.Context, r Runner, tag string, out io.Writer) error {
	return runStep(ctx, r, out, "Download MongoDB "+tag, "", []string{"docker", "pull", "mongo:" + tag})
}

// StopMongo gives MongoDB enough time to close its files. Otherwise Compose
// kills it after 10 seconds when the next version replaces it.
func StopMongo(ctx context.Context, r Runner, compose []string, o Options, out io.Writer) error {
	return runStep(ctx, r, out, "Stop MongoDB", "", composeCommand(compose, o, []string{"stop", "-t", "60", serviceMongo}))
}

// StartMongo starts only MongoDB, with the image in compose.yaml.
func StartMongo(ctx context.Context, r Runner, compose []string, o Options, out io.Writer) error {
	return runStep(ctx, r, out, "Start MongoDB", "", composeCommand(compose, o, []string{"up", "-d", "--wait", "mongo"}))
}
