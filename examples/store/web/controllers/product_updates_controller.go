package controllers

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ProductUpdatesController struct {
	web.Controller
	DB record.DB
}

func (c ProductUpdatesController) Handler() http.HandlerFunc {
	return web.Action(c, web.WithID((*ProductUpdatesController).Update))
}

func (c *ProductUpdatesController) Update(ctx context.Context, id int64) (web.Response, error) {
	r := c.Request
	format := c.Negotiate("text/plain", web.JSON)
	if format == "" {
		return web.RenderText("Expected text/plain or application/json.\n", http.StatusNotAcceptable), nil
	}
	rejectPatch := func(status int, message string) web.Response {
		var issues model.Errors[inventory.Product]
		issues.AddBase("invalid", message)
		return patchFailure(format, status, issues)
	}
	input, err := web.JSONOrForm(r, "")
	switch err {
	case web.ErrInvalidJSON:
		return rejectPatch(400, "Invalid product edit."), nil
	case web.ErrUnsupportedMediaType:
		return rejectPatch(415, "Expected JSON or form data."), nil
	case nil:
	default:
		return nil, err
	}
	version, err := web.ParamInt64(input, "version")
	if err != nil || version < 0 {
		return rejectPatch(400, "Invalid edit version."), nil
	}
	_, err = inventory.PatchProduct(ctx, c.DB, id, version, web.Edit(input, productFields))
	if err != nil {
		if !report.Single(err) {
			return nil, err
		}
		var issues model.Errors[inventory.Product]
		if errors.As(err, &issues) {
			return patchFailure(format, 422, issues), nil
		}
		if errors.Is(err, inventory.ErrStale) {
			return rejectPatch(409, "Product changed."), nil
		}
		return nil, err
	}
	return web.Head(http.StatusNoContent), nil
}

func patchFailure(format string, status int, issues model.Errors[inventory.Product]) web.Response {
	if format != web.JSON {
		return web.RenderText(issues.Error()+"\n", status)
	}
	return web.RenderJSON(issues, status)
}
