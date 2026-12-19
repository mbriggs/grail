package users_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
)

func TestProfilePortrait(t *testing.T) {
	client, token := profileClient(t)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token, Path: "/"})
	client.Get(paths.AvatarPath("invalid"), 404)
	page := client.Get(paths.ProfilePath, 200).Body.String()
	_, rest, found := strings.Cut(page, `id="preview" src="`)
	path, _, end := strings.Cut(rest, `"`)
	if !found || !end {
		t.Fatal("missing profile portrait")
	}
	response := client.Get(path, 200)
	if response.Header().Get("Cache-Control") != "private, no-cache" || len(response.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("expected private revalidation without cookies")
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Path: "/", MaxAge: -1})
	client.Get(path, http.StatusFound)
	if !strings.Contains(response.Body.String(), ">AL</text>") {
		t.Fatal("missing initials")
	}
}
