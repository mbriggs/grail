package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func (c *productsController) Patch(ctx context.Context) (web.Response, error) {
	r := c.Request
	c.Header().Add("Vary", "Accept")
	format := web.Negotiate(r, "text/plain", web.JSON)
	if format == "" {
		return reject(http.StatusNotAcceptable, "Expected text/plain or application/json."), nil
	}
	rejectPatch := func(status int, message string) web.Response {
		var issues model.Errors[inventory.Product]
		issues.AddBase("invalid", message)
		return patchFailure(format, status, issues)
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	version, valid := editVersion(r)
	var edit func(inventory.Product) (inventory.Product, error)
	switch media {
	case "application/json":
		// FormProtection bounds the body, including chunked requests.
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		object, ok := patchObject(body)
		if !ok {
			return rejectPatch(400, "Invalid product edit."), nil
		}
		version, err = strconv.ParseInt(string(object["version"]), 10, 64)
		valid = err == nil && version >= 0
		edit = func(row inventory.Product) (inventory.Product, error) {
			return productFields.ApplyJSON(row, object)
		}
	case "application/x-www-form-urlencoded":
		edit = func(row inventory.Product) (inventory.Product, error) {
			return productFields.Apply(row, r.PostForm)
		}
	case "multipart/form-data":
		edit = func(row inventory.Product) (inventory.Product, error) {
			return productFields.ApplyMultipart(row, r.MultipartForm)
		}
	default:
		return rejectPatch(415, "Expected JSON or form data."), nil
	}
	if !valid {
		return rejectPatch(400, "Invalid edit version."), nil
	}
	_, err := inventory.PatchProduct(ctx, c.DB, c.ID, version, edit)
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
	return func(w http.ResponseWriter) error {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}, nil
}

func patchFailure(format string, status int, issues model.Errors[inventory.Product]) web.Response {
	if format != web.JSON {
		return reject(status, issues.Error())
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.JSON)
		w.WriteHeader(status)
		return json.NewEncoder(w).Encode(issues)
	}
}

// Decode one flat object before taking the row lock. Unmarshaling directly
// into a map would silently accept repeated fields, including version.
func patchObject(body []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, false
	}
	object := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || object[name] != nil {
			return nil, false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, false
		}
		object[name] = value
	}
	return object, true
}
