package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func TestProductRollbackFailure(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Wrap(db)
	p, err := inventory.Products.Create(ctx, records, inventory.Products.Name.Set("Tea"), inventory.Products.InventoryCount.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/products/%d", p.ID)
	form := httptest.NewRecorder()
	Routes(records).ServeHTTP(form, httptest.NewRequestWithContext(ctx, "GET", path+"/edit", nil))
	match := regexp.MustCompile(`name="authenticity_token" value="([^"]+)"`).FindStringSubmatch(form.Body.String())
	if match == nil {
		t.Fatal("missing edit token", form.Code)
	}
	for _, tc := range []struct {
		form       url.Values
		name, path string
		status     int
	}{
		{name: "edit", path: path, form: url.Values{"_method": {"PATCH"}, "product[name]": {"Coffee"}, "product[inventory_count]": {"1"}, "version": {fmt.Sprint(p.LockVersion + 1)}}, status: 409},
		{name: "patch", path: "/api" + path, form: url.Values{"_method": {"PATCH"}, "product[name]": {" "}, "version": {fmt.Sprint(p.LockVersion)}}, status: 422},
		{name: "subscribe", path: path + "/subscribers", form: url.Values{"subscriber[email]": {"ada@example.org"}}, status: 303},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := testdb.CancelRollback(t, db)
			var events []report.Event
			requestCtx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
			send := func(db record.DB) *httptest.ResponseRecorder {
				r := httptest.NewRequestWithContext(requestCtx, "POST", tc.path, strings.NewReader(tc.form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("X-CSRF-Token", match[1])
				if tc.name == "patch" {
					r.Header.Set("Accept", "application/json")
				}
				for _, cookie := range form.Result().Cookies() {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				Routes(db).ServeHTTP(w, r)
				return w
			}
			if w := send(records); w.Code != tc.status || len(events) != 0 {
				t.Fatalf("clean rollback status %d, reports %d", w.Code, len(events))
			}
			w := send(pg.Wrap(conn))
			if w.Code != 500 || w.Header().Get("Location") != "" || len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, context.Canceled) {
				t.Fatalf("status %d, reports %d", w.Code, len(events))
			}
			failure, ok := errors.AsType[*record.RollbackError](events[0].Err)
			if !ok || errors.Is(events[0].Err, inventory.ErrStale) {
				t.Fatal(events[0].Err)
			}
			if tc.name == "patch" {
				var issues model.Errors[inventory.Product]
				if errors.As(events[0].Err, &issues) || !errors.As(failure.OpErr, &issues) || !issues.HasCode(inventory.Products.Name, "blank") || strings.Contains(w.Body.String(), "Enter a product name.") {
					t.Fatalf("lost or exposed validation failure: %v, %s", events[0].Err, w.Body)
				}
			} else if !errors.Is(failure.OpErr, inventory.ErrStale) {
				t.Fatal(events[0].Err)
			}
		})
	}
}
