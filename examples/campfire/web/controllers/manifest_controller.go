package controllers

import (
	"cmp"
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type ManifestController struct {
	web.Controller
	DB record.DB
}

func (c *ManifestController) Show(ctx context.Context) (web.Response, error) {
	page, err := accounts.SignInPage(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	c.Header().Set("Cache-Control", "no-cache")
	logo := page.LogoPath()
	type fields = map[string]string
	return web.RenderJSON(map[string]any{
		"name": cmp.Or(page.Name, "Campfire"),
		"icons": []fields{
			{"src": page.SmallLogoPath(), "type": "image/png", "sizes": "192x192"},
			{"src": logo, "type": "image/png", "sizes": "512x512"},
			{"src": logo, "type": "image/png", "sizes": "512x512", "purpose": "maskable"},
		},
		"start_url": "/", "scope": "/", "display": "standalone",
		"description": "A chat app from the makers of Basecamp and HEY.",
		"categories":  []string{"social", "business", "productivity"},
		"theme_color": "#ffffff", "background_color": "#ffffff",
		"shortcuts": []map[string]any{
			{"name": "New chat room", "description": "Open Campfire and start a new chat room", "url": helpers.RoomHelper{}.NewOpenRoomPath(), "icons": []fields{{"src": "/assets/add.svg", "sizes": "any"}}},
			{"name": "My profile", "description": "Open Campfire and view your profile", "url": paths.ProfilePath, "icons": []fields{{"src": "/assets/person.svg", "sizes": "any"}}},
		},
		"screenshots": []fields{
			{"src": "/assets/android-chat.png", "sizes": "1080x2400", "form_factor": "narrow", "label": "Campfire is an installable, self-hosted group chat system."},
			{"src": "/assets/android-sidebar.png", "sizes": "1080x2400", "form_factor": "narrow", "label": "Easily invite people. Make rooms. @mentions, DMs, and mobile support."},
			{"src": "/assets/android-dark-mode.png", "sizes": "1080x2400", "form_factor": "narrow", "label": "Full support for dark mode, customizable to your brand."},
		},
	}, http.StatusOK), nil
}
