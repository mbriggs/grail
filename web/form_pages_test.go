package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/params"
)

type pageEditor struct {
	Controller
	Paths
}

func TestFormPageAccess(t *testing.T) {
	ctx := t.Context()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/products/7", nil)
	r.SetPathValue("id", "7")
	c := &pageEditor{Controller: Controller{Request: r}, Paths: "/products"}
	denied := errors.New("access revoked")
	allowed := true
	finds := 0
	pages := FormPages("products", func(_ *pageEditor, _ context.Context, id int64) (int64, error) {
		finds++
		if !allowed {
			return 0, denied
		}
		return id, nil
	}, func(target FormTarget, row int64, req *http.Request) (Form[int64], int64) {
		if target.ID != row || req != nil {
			t.Fatal(target, row, req)
		}
		return NewForm[int64]("product", c.Paths, row, nil), row
	})
	create, err := pages.New.action(c, ctx)
	if err != nil || create.ID != 0 || finds != 0 {
		t.Fatal(create, err)
	}
	edit, err := pages.Edit.action(c, ctx)
	if err != nil || edit.ID != 7 || finds != 1 {
		t.Fatal(edit, err)
	}
	for _, form := range []Form[int64]{create, edit} {
		if response, err := pages.Invalid(c, ctx, form); err != nil || response == nil {
			t.Fatal(response, err)
		}
	}
	if finds != 2 {
		t.Fatal(finds)
	}
	allowed = false
	if response, err := pages.Invalid(c, ctx, edit); response != nil || !errors.Is(err, denied) {
		t.Fatal("redisplayed after revocation", err)
	}
	if _, err := pages.Edit.action(c, ctx); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	stale := errors.New("stale")
	pages = pages.WithConflict(stale)
	for _, tc := range []struct {
		failure error
		status  int
	}{{nil, 204}, {fmt.Errorf("save: %w", stale), 409}} {
		response, err := pages.AfterWrite(Head(204), tc.failure)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := Send(ctx, w, response); err != nil || w.Code != tc.status {
			t.Fatal(w.Code, err)
		}
	}
	if response, err := pages.AfterWrite(Head(204), denied); response != nil || !errors.Is(err, denied) {
		t.Fatal(err)
	}
}
func TestVersionedAction(t *testing.T) {
	calls := 0
	action := WithVersion(func(_ *pageEditor, _ context.Context, id int64, v int32) (Response, error) {
		calls++
		if id != 9 || v != 2 {
			t.Fatal(id, v)
		}
		return Head(204), nil
	})
	for _, versions := range [][]string{nil, {"2", "2"}, {"-1"}, {"2147483648"}, {"2"}} {
		ctx := t.Context()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/products/9?version=2", nil)
		r.SetPathValue("id", "9")
		r.PostForm = url.Values{"version": versions}
		response, err := action(&pageEditor{Controller: Controller{Request: r}}, ctx)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		want := 400
		if len(versions) == 1 && versions[0] == "2" {
			want = 204
		}
		if err := Send(ctx, w, response); err != nil || w.Code != want {
			t.Fatal(versions, w.Code, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
func TestNestedChildScope(t *testing.T) {
	child := Child[int]{Scope: "items[3]"}
	scope, rows := child.Nested("codes")
	if scope != "items[3][codes]" || rows != nil {
		t.Fatal(scope, rows)
	}
	child.Submitted = &params.IndexedRow{Children: map[string][]params.IndexedRow{"codes": {{Position: 4}}}}
	scope, rows = child.Nested("codes")
	if scope != "items[3][codes]" || len(rows) != 1 || rows[0].Position != 4 {
		t.Fatal(scope, rows)
	}
}
