package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestSettingsPages(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	page := request(srv, http.MethodGet, "/settings", nil, loginCookies(t, srv, alice, fakePassword)).Body.String()
	parts := strings.Split(page, `class="settingsPage"`)
	want := []struct{ id, content, notContent string }{
		{"user", `name="fullName"`, `name="password"`},
		{"security", `name="password"`, `name="fullName"`},
		{"appearance", `id="themes"`, `name="oldPassword"`},
	}
	menu := regexp.MustCompile(`data-page="(\w+)"`).FindAllStringSubmatch(page, -1)
	if len(parts) != len(want)+1 || len(menu) != len(want) {
		t.Fatalf("%d pages, menu %v", len(parts)-1, menu)
	}
	for i, w := range want {
		if menu[i][1] != w.id || !strings.HasSuffix(parts[i], `id="`+w.id+`" `) {
			t.Errorf("page %d isn't %s, menu %s", i, w.id, menu[i][1])
		}
		if !strings.Contains(parts[i+1], w.content) || strings.Contains(parts[i+1], w.notContent) {
			t.Errorf("%s has the wrong content", w.id)
		}
	}
	if !strings.Contains(parts[2], `id="encryptionMailboxes"`) {
		t.Error("the encryption isn't under security")
	}
}
