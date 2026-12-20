package web_test

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/web"
)

func TestRecordForm(t *testing.T) {
	type row struct {
		Name        string `db:"name"`
		LockVersion int64  `db:"lock_version"`
		Count       int32  `db:"count"`
		Admin       bool   `db:"admin"`
	}
	type input struct {
		Name  string `form:"name" label:"Title" control:"textarea"`
		Count int32  `form:"count" label:"Quantity"`
		Admin bool
	}
	bind := web.RecordForm[row, input]("item")
	target := web.Paths("/items").Form(4)
	old := row{Name: "Cup", Count: 2, LockVersion: 5, Admin: true}
	f, in := bind(target, old, nil)
	if f.Version != 5 || f.ID != 4 || in.Admin || in.Count != 2 || len(f.Fields) != 2 || f.Fields[0].Kind != "textarea" || f.Fields[0].Value != "Cup" {
		t.Fatal(f, in)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/?item[count]=1", nil)
	r.PostForm = url.Values{"item[name]": {"Tea"}, "item[count]": {"3"}, "item[admin]": {"1"}}
	f, in = bind(target, old, r)
	if !f.OK() || in != (input{Name: "Tea", Count: 3}) {
		t.Fatal(f, in)
	}
	for _, raw := range [][]string{nil, {"3", "4"}, {"bad"}} {
		r.PostForm["item[count]"] = raw
		f, _ = bind(target, old, r)
		if f.OK() || len(f.Issues) != 1 || f.Issues[0].Field != "count" || f.Fields[0].Value != "Tea" {
			t.Fatal(f)
		}
	}
	r.PostForm["item[count]"] = []string{"3"}
	r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"item[count]": {{Filename: "file"}}}}
	f, _ = bind(target, old, r)
	if f.OK() {
		t.Fatal("accepted file for count")
	}
}

func TestRecordFormMismatch(t *testing.T) {
	type row struct {
		Count int32 `db:"count"`
	}
	type input struct {
		Count string `form:"count" label:"Count"`
	}
	defer func() {
		if recover() == nil {
			t.Fatal("expected startup validation")
		}
	}()
	web.RecordForm[row, input]("item")
}

type editController struct {
	web.Controller
	web.Paths
}

func TestFormPagesJoinedConflict(t *testing.T) {
	stale := errors.New("stale row")
	pages := web.FormPages("products", func(*editController, context.Context, int64) (int, error) { return 0, nil }, func(web.FormTarget, int, *http.Request) (web.Form[int], int) { return web.Form[int]{}, 0 }).WithConflict(stale)
	failure := errors.Join(stale, errors.New("storage unavailable"))
	if response, err := pages.AfterWrite(web.Head(204), failure); !errors.Is(err, failure) || response != nil {
		t.Fatal("conflict masked another error", err)
	}
}
