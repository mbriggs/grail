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

// A domain permission check can fail even after a controller filter passes.
// Preserve other failures, including a failed rollback alongside a denial.
func PermissionResult(response web.Response, err error) (web.Response, error) {
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}
