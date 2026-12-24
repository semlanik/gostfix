package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The wizard is started with "go run" in a fresh clone, where the code generated
// from *.proto doesn't exist.
func TestWizardNeedsNoGeneratedCode(t *testing.T) {
	const format = `{{$dir := .Dir}}{{range .GoFiles}}{{$dir}}/{{.}}{{"\n"}}{{end}}`
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}"+format+"{{end}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "gostfixwizard/main.go") {
		t.Fatalf("unexpected files:\n%s", out)
	}
	for file := range strings.Lines(string(out)) {
		if strings.HasSuffix(strings.TrimSpace(file), ".pb.go") && !strings.Contains(file, "/pkg/mod/") {
			t.Errorf("the wizard needs %s", file)
		}
	}
}
