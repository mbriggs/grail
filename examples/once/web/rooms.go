package web

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type Rooms struct {
	ApplicationController
	Streams *signed.Verifier[int64]
}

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

type timeline struct {
	ID                   int64
	Name, Action, Stream string
	Posts                []domain.Post
}

func (c *Rooms) Show(ctx context.Context) (timeline, error) {
	id, err := strconv.ParseInt(c.Request.PathValue("room"), 10, 64)
	if err != nil || id <= 0 {
		return timeline{}, sql.ErrNoRows
	}
	var name string
	err = c.DB.QueryRowContext(ctx, `SELECT name FROM rooms JOIN memberships ON rooms.id=room_id WHERE user_id=? AND room_id=?`, c.UserID, id).Scan(&name)
	if err != nil {
		return timeline{}, err
	}
	cookie := http.Cookie{Name: "last_room", Path: "/", Value: strconv.FormatInt(id, 10), HttpOnly: true, Secure: web.IsHTTPS(c.Request), SameSite: http.SameSiteLaxMode, MaxAge: 31536000}
	c.Header().Add("Set-Cookie", cookie.String())
	stream, err := c.Streams.SignURL(id, time.Time{})
	if err != nil {
		return timeline{}, err
	}
	posts, err := domain.History(ctx, c.DB, id, c.UserID)
	return timeline{Stream: stream, ID: id, Name: name, Action: c.Paths.Show(id) + "/messages", Posts: posts}, err
}
