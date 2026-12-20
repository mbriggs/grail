package controllers

import (
	"database/sql"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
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
	if report.IsOnly(err, sql.ErrNoRows) {
		return "/", nil
	}
	if err != nil {
		return "", err
	}
	return paths.Room(id), nil
}

// InvalidInput rejects malformed fields without echoing their contents.
// A second failure must still reach the application error handler.
func InvalidInput(err error) (web.Response, error) {
	if err != nil && !report.Single(err) {
		return nil, err
	}
	return web.Head(http.StatusBadRequest), nil
}

// ValidationMessage returns only the known user-facing text. A wrapper
// can contain private details and a second error must still be reported.
func ValidationMessage(err error, allowed ...error) (string, bool) {
	for _, known := range allowed {
		if report.IsOnly(err, known) {
			return known.Error(), true
		}
	}
	return "", false
}

// PermissionResult handles a domain denial even after a controller filter
// passes. It preserves other errors, including rollback failures.
func PermissionResult(response web.Response, err error) (web.Response, error) {
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}
