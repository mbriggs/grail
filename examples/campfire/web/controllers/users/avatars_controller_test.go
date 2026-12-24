package users_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
)

func TestProfilePortrait(t *testing.T) {
	client, token := profileClient(t)
	client.SetSession(controllers.SessionCookie, token)
	client.Get(paths.AvatarPath("invalid"), 404)
	page := client.Get(paths.ProfilePath, 200).Body.String()
	image := regexp.MustCompile(`<img src="([^"]+)"[^>]* id="preview"`).FindStringSubmatch(page)
	if image == nil {
		t.Fatal("missing profile portrait")
	}
	path := image[1]
	response := client.Get(path, 200)
	if response.Header().Get("Cache-Control") != "private, no-cache" || len(response.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("expected private revalidation without cookies")
	}
	client.SetSession(controllers.SessionCookie, "")
	client.Get(path, http.StatusFound)
	if !strings.Contains(response.Body.String(), ">AL</text>") {
		t.Fatal("missing initials")
	}
}
