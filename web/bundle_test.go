package web

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
)

// The pages would call the API with old messages.
func TestBundleIsCurrent(t *testing.T) {
	proto, err := os.ReadFile("../api/gostfix/v1/api.proto")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := os.Open("js/api.js")
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	first, err := bufio.NewReader(bundle).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("/* api.proto sha256:%x */\n", sha256.Sum256(proto)); first != want {
		t.Errorf("js/api.js is for another api.proto, run web/api/build.sh: %s", first)
	}
}
