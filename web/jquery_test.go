package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// What jQuery 4 removed, and the short forms of on() that it is going to remove.
var oldJQuery = regexp.MustCompile(`(\$|\bjQuery)\.(isArray|parseJSON|trim|type|now|isNumeric|isFunction|isWindow|camelCase|nodeName|cssNumber|cssProps|unique|fx\.interval)\b` +
	`|\.(bind|unbind|delegate|undelegate)\(` +
	`|\$\([^()]*\)\.(blur|focus|focusin|focusout|resize|scroll|click|dblclick|mousedown|mouseup|mousemove|mouseover|mouseout|mouseenter|mouseleave|change|select|submit|keydown|keypress|keyup|contextmenu|hover)\(`)

func TestScriptsWorkWithJQuery(t *testing.T) {
	scripts, _ := filepath.Glob("js/*.js")
	templates, _ := filepath.Glob("templates/*.html")
	if len(scripts) < 2 || len(templates) == 0 {
		t.Fatalf("%d scripts, %d templates", len(scripts), len(templates))
	}
	versions := 0
	for _, path := range append(scripts, templates...) {
		if strings.HasPrefix(path, "js/jquery-") {
			versions++
			continue
		}
		if path == filepath.Join("js", "api.js") {
			continue // made from libraries that don't use jQuery
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if found := oldJQuery.FindString(line); found != "" {
				t.Errorf("%s:%d: %s", path, i+1, found)
			}
		}
	}
	if versions != 1 {
		t.Errorf("%d versions of jQuery", versions)
	}
}

// A page without one of its scripts looks fine and does nothing.
func TestTemplatesNameExistingScripts(t *testing.T) {
	names := regexp.MustCompile(`<script[^>]*\ssrc="/([^"?]+)`)
	templates, _ := filepath.Glob("templates/*.html")
	found := 0
	for _, path := range templates {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names.FindAllStringSubmatch(string(data), -1) {
			found++
			if _, err := os.Stat(filepath.FromSlash(name[1])); err != nil {
				t.Errorf("%s: %v", path, err)
			}
		}
	}
	if found == 0 {
		t.Error("no scripts")
	}
}
