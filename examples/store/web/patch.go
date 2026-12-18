package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func (c *productsController) Patch(ctx context.Context) (web.Response, error) {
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
	object, err := web.JSONOrForm(r, "")
	switch err {
	case web.ErrInvalidJSON:
		return rejectPatch(400, "Invalid product edit."), nil
	case web.ErrUnsupportedMediaType:
		return rejectPatch(415, "Expected JSON or form data."), nil
	case nil:
	default:
		return nil, err
	}
	version, valid := editVersion(r)
	edit := web.FormEdit(r, productFields)
	if object != nil {
		version, err = strconv.ParseInt(string(object["version"]), 10, 64)
		valid = err == nil && version >= 0
		edit = func(row inventory.Product) (inventory.Product, error) {
			return productFields.ApplyJSON(row, object)
		}
	}
	if !valid {
		return rejectPatch(400, "Invalid edit version."), nil
	}
	_, err = inventory.PatchProduct(ctx, c.DB, c.ResourceID, version, edit)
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
