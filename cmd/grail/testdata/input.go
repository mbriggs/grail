package input_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/input"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestOptionalListingPhoto(t *testing.T) {
	type listing struct {
		Name  string                `db:"name"`
		Photo *multipart.FileHeader `db:"photo"`
	}
	fields := params.Permit(model.Field[listing, string]("name"), model.Field[listing, *multipart.FileHeader]("photo")).Must()
	r := webtest.Multipart(t, "/", url.Values{"listing[name]": {"Tea"}}, webtest.File{Field: "listing[photo]"})
	if err := r.ParseMultipartForm(4096); err != nil {
		t.Fatal(err)
	}
	defer r.MultipartForm.RemoveAll()
	edit, err := web.Permitted(r, fields)
	if err != nil || edit.Name != "Tea" || edit.Photo != nil {
		t.Fatal(edit, err)
	}
}

func TestListingEdit(t *testing.T) {
	old := input.Listing{Name: "Coffee", Quantity: new(int64(3)), OwnerID: 12}
	values := url.Values{"listing[name]": {"Tea"}, "listing[featured]": {"0", "1"}, "listing[owner_id]": {"1"}}
	next, err := input.Edit.Apply(old, values)
	if err != nil || next.Name != "Tea" || !next.Featured || next.OwnerID != 12 || next.Quantity != old.Quantity {
		t.Fatal(next, err)
	}
	for _, bad := range []url.Values{
		{"listing[name]": {"a", "b"}},
		{"listing[quantity]": {""}},
		{"listing[owner_id]": {"1"}},
	} {
		if got, err := input.Edit.Apply(old, bad); err == nil || got != old {
			t.Fatal(got, err)
		}
	}
	form := &multipart.Form{Value: values, File: map[string][]*multipart.FileHeader{"listing[quantity]": {{Filename: "private"}}}}
	for _, submitted := range [][]string{nil, {"1"}} {
		values["listing[quantity]"] = submitted
		if got, err := input.Edit.ApplyMultipart(old, form); err == nil || got != old || *old.Quantity != 3 {
			t.Fatal(got, err)
		}
	}
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal([]byte(`{"quantity":null,"owner_id":10}`), &fields); err != nil {
		t.Fatal(err)
	}
	cleared, err := input.Edit.ApplyJSON(next, fields)
	if err != nil || cleared.Quantity != nil || cleared.Name != "Tea" || cleared.OwnerID != 12 || *old.Quantity != 3 {
		t.Fatal(cleared, err)
	}
}

func TestValidationResponses(t *testing.T) {
	var listing model.Errors[input.Listing]
	listing.AddCode(model.Field[input.Listing, string]("name"), "blank", "Enter <name>.")
	listing.AddBase("closed", "Shop closed.")
	var product model.Errors[domain.Product]
	product.AddCode(domain.Products.InventoryCount, "negative", "Check <stock>.")
	product.AddBase("closed", "Shop closed.")
	for _, tc := range []struct {
		failure                       error
		field, code, message, escaped string
	}{
		{listing.Err(), "name", "blank", "Enter <name>.", "Enter &lt;name&gt;."},
		{product.Err(), "inventory_count", "negative", "Check <stock>.", "Check &lt;stock&gt;."},
	} {
		for _, format := range []string{web.HTML, web.JSON, "image/png"} {
			r := httptest.NewRequest("POST", "/", nil)
			r.Header.Set("Accept", format)
			response, err := input.Invalid(r, fmt.Errorf("save: %w", tc.failure))
			if err != nil || response == nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			if err := web.Send(t.Context(), w, response); err != nil {
				t.Fatal(err)
			}
			if w.Header().Get("Vary") != "Accept" {
				t.Fatal(w.Header())
			}
			if format == "image/png" {
				if w.Code != 406 || w.Body.Len() != 0 {
					t.Fatal(w)
				}
				continue
			}
			if w.Code != 422 || !strings.HasPrefix(w.Header().Get("Content-Type"), format) {
				t.Fatal(w)
			}
			if format == web.HTML {
				if w.Body.String() != "<p>"+tc.field+": "+tc.escaped+"</p><p>Shop closed.</p>" {
					t.Fatal(w.Body)
				}
			} else {
				var got []model.Issue
				want := []model.Issue{{Field: tc.field, Code: tc.code, Message: tc.message}, {Code: "closed", Message: "Shop closed."}}
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !slices.Equal(got, want) {
					t.Fatal(got, err)
				}
			}
		}
		joined := errors.Join(tc.failure, errors.New("rollback failed"))
		if response, err := input.Invalid(httptest.NewRequest("POST", "/", nil), joined); response != nil || err != joined {
			t.Fatal("masked rollback", err)
		}
	}
}
