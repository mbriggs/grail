package controllers

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

func PageNumber(q url.Values) (int32, error) {
	if !q.Has("page") {
		return 1, nil
	}
	page, err := params.Scalar[int32](q["page"])
	if err != nil || page <= 0 {
		return 0, sql.ErrNoRows
	}
	return page, nil
}

func RoomPath(id int64, err error) (string, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return "/", nil
	}
	if err != nil {
		return "", err
	}
	return paths.Room(id), nil
}

// PermissionResult handles a domain denial even after a controller filter
// passes. It preserves other errors, including rollback failures.
func PermissionResult(response web.Response, err error) (web.Response, error) {
	if errors.Is(err, accounts.ErrForbidden) {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}
