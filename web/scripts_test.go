/*
 * MIT License
 *
 * Copyright (c) 2026 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package web

import (
	"os"
	"os/exec"
	"testing"
)

// TestViewJS runs the tests of js/view.js.
func TestViewJS(t *testing.T) {
	runNodeTest(t, "js/view.js", "testdata/view_test.js")
}

// TestAPIJS runs the tests of js/api.js, which is made from api/index.js.
func TestAPIJS(t *testing.T) { runNodeTest(t, "js/api.js", "testdata/api_test.js") }

// TestIndexJS runs the tests of js/index.js.
func TestIndexJS(t *testing.T) { runNodeTest(t, "js/index.js", "testdata/index_test.js") }

// TestEncryptionJS runs the tests of js/encryption.js.
func TestEncryptionJS(t *testing.T) {
	runNodeTest(t, "js/encryption.js", "testdata/encryption_test.js")
}

// TestFormsJS runs the tests of js/forms.js.
func TestFormsJS(t *testing.T) { runNodeTest(t, "js/forms.js", "testdata/forms_test.js") }

// TestSettingsJS runs the tests of js/settings.js.
func TestSettingsJS(t *testing.T) { runNodeTest(t, "js/settings.js", "testdata/settings_test.js") }

// TestSendingJS runs the tests of js/sending.js.
func TestSendingJS(t *testing.T) { runNodeTest(t, "js/sending.js", "testdata/sending_test.js") }

// TestThemeJS runs the tests of js/theme.js.
func TestThemeJS(t *testing.T) { runNodeTest(t, "js/theme.js", "testdata/theme_test.js") }

// TestNotificationsJS runs the tests of js/notifications.js.
func TestNotificationsJS(t *testing.T) {
	runNodeTest(t, "js/notifications.js", "testdata/notifications_test.js")
}

func runNodeTest(t *testing.T, script, tests string) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node isn't installed")
	}
	// Opened here, so that go test doesn't take an old result after a change.
	for _, name := range []string{script, tests} {
		if _, err := os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command(node, "--test", tests).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
