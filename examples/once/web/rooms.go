package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/mbriggs/grail/web"
)

type Rooms struct{ ApplicationController }

func (c *Rooms) Welcome(ctx context.Context) (web.Response, error) {
	var id int64
	if cookie, err := c.Request.Cookie("last_room"); err == nil {
		id, _ = strconv.ParseInt(cookie.Value, 10, 64)
	}
	err := c.DB.QueryRowContext(ctx, `SELECT room_id FROM memberships WHERE user_id=? ORDER BY room_id=? DESC,room_id LIMIT 1`, c.UserID, id).Scan(&id)
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(id)), nil
}

func (c *Rooms) Show(ctx context.Context) (string, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return "", err
	}
	var name string
	err = c.DB.QueryRowContext(ctx, `SELECT name FROM rooms JOIN memberships ON rooms.id=room_id WHERE user_id=? AND room_id=?`, c.UserID, id).Scan(&name)
	if err != nil {
		return "", err
	}
	cookie := http.Cookie{Name: "last_room", Path: "/", Value: strconv.FormatInt(id, 10), HttpOnly: true, Secure: web.IsHTTPS(c.Request), SameSite: http.SameSiteLaxMode, MaxAge: 31536000}
	c.Header().Add("Set-Cookie", cookie.String())
	return name, nil
}
