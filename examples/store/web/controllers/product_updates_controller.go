package controllers

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

var patchFields = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount).Must()

type ProductUpdatesController struct {
	web.Controller
	DB record.DB
}

func (c ProductUpdatesController) Handler() http.HandlerFunc {
	return web.BindActions(c, web.Methods[*ProductUpdatesController]{Update: web.WithID((*ProductUpdatesController).Update)}).Update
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
	if err != nil {
		switch web.ErrorStatus(err) {
		case http.StatusBadRequest:
			return rejectPatch(400, "Invalid product edit."), nil
		case http.StatusUnsupportedMediaType:
			return rejectPatch(415, "Expected JSON or form data."), nil
		}
		return nil, err
	}
	version, ok := editVersion(input)
	if !ok {
		return rejectPatch(400, "Invalid edit version."), nil
	}
	_, err = inventory.PatchProduct(ctx, c.DB, id, version, web.Edit(input, patchFields))
	if err != nil {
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
