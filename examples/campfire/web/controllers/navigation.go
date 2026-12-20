package controllers

import (
	"database/sql"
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
	if web.ErrorStatus(err) == http.StatusNotFound {
		return "/", nil
	}
	if err != nil {
		return "", err
	}
	return paths.Room(id), nil
}

// AccountStatus gives browser controllers a common response for account failures.
var AccountStatus = web.ClientErrors{
	accounts.ErrForbidden:    http.StatusForbidden,
	accounts.ErrUnauthorized: http.StatusUnauthorized,
	accounts.ErrRegistered:   http.StatusConflict,
}.Status

// PermissionResult handles a domain denial even after a controller filter
// passes. It preserves other errors, including rollback failures.
func PermissionResult(response web.Response, err error) (web.Response, error) {
	if AccountStatus(err) == http.StatusForbidden {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}
