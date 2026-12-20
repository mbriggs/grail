package rooms

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type BaseController struct {
	helpers.RoomHelper
	controllers.ApplicationController
}

func (c *BaseController) missingRoom() (web.Response, error) {
	return c.RedirectAlert("/", "Room not found or inaccessible")
}

func (c *BaseController) destroyRoom(ctx context.Context, id int64, namespace string) (web.Response, error) {
	err := chat.DestroyRoom(ctx, c.DB, c.UserID, id, namespace)
	return c.roomResult(web.RedirectTo("/", 302), err)
}

// A stale room link takes the reader home. Nested requests for messages
// and files keep their own error responses.
func (c *BaseController) roomResult(page web.Response, err error) (web.Response, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return c.missingRoom()
	}
	return controllers.PermissionResult(page, err)
}

func (c *BaseController) rememberRoom(id int64) {
	// #nosec G124 -- TestWelcome checks Secure against the request scheme on HTTP and HTTPS.
	cookie := http.Cookie{Name: "last_room", Path: "/", Value: strconv.FormatInt(id, 10), HttpOnly: true, Secure: web.IsHTTPS(c.Request), SameSite: http.SameSiteLaxMode, Expires: time.Now().UTC().AddDate(20, 0, 0)}
	c.Header().Add("Set-Cookie", cookie.String())
}
