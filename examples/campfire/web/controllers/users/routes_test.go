package users_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
)

func TestPersonalPages(t *testing.T) {
	client, token := profileClient(t)
	const sidebar = "/users/me/sidebar"
	client.Get(sidebar, http.StatusFound)
	client.Get(paths.SubscriptionsPath, http.StatusFound)

	client.SetCookie(&http.Cookie{Name: "session_token", Value: token, Path: "/"})
	fragment := client.Get(sidebar, http.StatusOK).Body.String()
	if !strings.Contains(fragment, `id="shared-rooms"`) || strings.Contains(fragment, "<!doctype html>") {
		t.Fatal("expected the room list without the page layout")
	}
	page := client.Get(paths.SubscriptionsPath, http.StatusOK).Body.String()
	if !strings.Contains(page, "<!doctype html>") || !strings.Contains(page, `id="push_subscriptions"`) {
		t.Fatal("expected the device list inside the page layout")
	}
}
