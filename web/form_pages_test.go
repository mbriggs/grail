package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

type pageEditor struct {
	Controller
	Paths
}

func (c *pageEditor) LoadViews(entries ...ViewBinding) {
	const editor = "edit {{ data.ID }}" +
		"{% if data.Stale %} stale {{ data.Version }} {{ data.EditorPath() }}" +
		"{% for field in data.Fields %} {{ field.Value }}{% end %}{% end %}"
	views, err := LoadViews(fstest.MapFS{
		"products/index.html.grail": {Data: []byte("index")},
		"products/show.html.grail":  {Data: []byte("show {{ data }}")},
		"products/new.html.grail":   {Data: []byte("new {{ data.ID }}")},
		"products/edit.html.grail":  {Data: []byte(editor)},
	}, entries...)
	if err != nil {
		panic(err)
	}
	c.Views = views
}

func TestBindPages(t *testing.T) {
	c := pageEditor{Paths: "/products"}
	find := func(_ *pageEditor, _ context.Context, id int64) (int64, error) { return id, nil }
	index := Page("products/index", func(*pageEditor, context.Context) ([]int64, error) { return nil, nil })
	show := Page("products/show", WithID(find))
	stale := errors.New("stale")
	forms := FormPages("products", find, func(target FormTarget, row int64, _ *http.Request) (Form[int64], int64) {
		return newForm[int64]("product", c.Paths, target.ID, nil), row
	}).WithConflict(stale)
	write := func(*pageEditor, context.Context) (Response, error) {
		return RenderText("create", http.StatusCreated), nil
	}
	update := func(c *pageEditor, ctx context.Context) (Response, error) {
		f := newForm[int64]("product", c.Paths, 7, url.Values{"product[name]": {"Red & Blue"}})
		f.Version = 3
		text(&f, model.Field[int64, string]("name"), "Name", "original")
		return forms.AfterSave(c, ctx, f, Head(204), fmt.Errorf("update: %w", stale))
	}
	actions := BindPages(c, index, show, forms, Methods[*pageEditor]{Create: write, Update: update}, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "yes")
			next(w, r)
		}
	})
	for _, tc := range []struct {
		action       http.HandlerFunc
		method, want string
		status       int
	}{
		{actions.Index, "GET", "index", 200},
		{actions.Show, "GET", "show 7", 200},
		{actions.New, "GET", "new 0", 200},
		{actions.Edit, "GET", "edit 7", 200},
		{actions.Create, "POST", "create", 201},
		{actions.Update, "PATCH", "edit 7 stale 3 /products/7/edit Red &amp; Blue", 409},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/products", nil)
		r.SetPathValue("id", "7")
		w := httptest.NewRecorder()
		tc.action(w, r)
		if w.Code != tc.status || w.Body.String() != tc.want || w.Header().Get("X-Wrapped") != "yes" {
			t.Errorf("%s returned %d %q %v", tc.want, w.Code, w.Body.String(), w.Header())
		}
	}
	for name, methods := range map[string]Methods[*pageEditor]{
		"index": {Index: write}, "show": {Show: write}, "new": {New: write}, "edit": {Edit: write},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted duplicate read action")
				}
			}()
			BindPages(c, index, show, forms, methods)
		})
	}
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
		return newForm[int64]("product", c.Paths, row, nil), row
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
	var invalid model.Errors[int64]
	invalid.AddBase("missing", "Choose a product.")
	rejected := fmt.Errorf("write: %w", invalid.Err())
	for _, form := range []Form[int64]{create, edit} {
		if response, err := pages.AfterSave(c, ctx, form, nil, rejected); err != nil || response == nil {
			t.Fatal(response, err)
		}
	}
	if finds != 3 {
		t.Fatal(finds)
	}
	allowed = false
	if response, err := pages.AfterSave(c, ctx, edit, nil, rejected); response != nil || !errors.Is(err, denied) {
		t.Fatal("redisplayed a rejected write after revocation", err)
	}
	if response, err := pages.Invalid(c, ctx, edit); response != nil || !errors.Is(err, denied) {
		t.Fatal("redisplayed after revocation", err)
	}
	if _, err := pages.Edit.action(c, ctx); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	stale := errors.New("stale")
	pages = pages.WithConflict(stale)
	submitted := newForm[int64]("product", c.Paths, 7, url.Values{})
	if response, err := pages.AfterSave(c, ctx, submitted, nil, stale); response != nil || !errors.Is(err, denied) {
		t.Fatal("redisplayed a stale edit after revocation", err)
	}
	before := finds
	reply := httptest.NewRecorder()
	deleted, deleteErr := pages.AfterWrite(Head(204), stale)
	if deleteErr != nil {
		t.Fatal(deleteErr)
	}
	if sendErr := Send(ctx, reply, deleted); sendErr != nil || reply.Code != http.StatusConflict || reply.Body.Len() == 0 || finds != before {
		t.Fatal("stale delete", reply.Code, reply.Body.String(), finds, sendErr)
	}
	for _, tc := range []struct {
		failure error
		status  int
	}{{nil, 204}, {fmt.Errorf("save: %w", stale), 409}} {
		response, err := pages.AfterSave(c, ctx, edit, Head(204), tc.failure)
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

func TestFormSaveFailure(t *testing.T) {
	ctx := t.Context()
	stale := errors.New("stale")
	pages := ResourceForms[*pageEditor, int64]{}.WithConflict(stale)
	submitted := newForm[int64]("product", "/products", 7, url.Values{})
	var invalid model.Errors[int64]
	invalid.AddBase("missing", "Choose a product.")
	var foreign model.Errors[string]
	foreign.AddBase("missing", "Choose an author.")
	failure := errors.New("lost connection")
	for _, err := range []error{
		foreign.Err(), model.Errors[int64]{}, errors.Join(invalid.Err(), failure),
		&errtree.RollbackError{OpErr: invalid.Err(), RollbackErr: failure},
		errors.Join(stale, failure), &errtree.RollbackError{OpErr: stale, RollbackErr: failure},
	} {
		for _, form := range []Form[int64]{{}, submitted} {
			if response, got := pages.AfterSave(nil, ctx, form, nil, err); response != nil || !errors.Is(got, err) {
				t.Fatal(response, got)
			}
		}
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
	child := ChildRecord[int, struct{}]{Scope: "items[3]"}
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
