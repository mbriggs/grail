import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("errors",10))
  const controller="web/controllers/posts/posts_controller.go", routes="web/routes.go"
  assert.match(code("--debug-errors"),/^grail server/)

  write("web/samples/samples.go",`package samples

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type rates struct{}

func (rates) Today(context.Context) (int, error) { return 0, fmt.Errorf("away") }

type controller struct{ Rates rates }

func Wrap(err error) error {
	${code("fmt.Errorf(")}	return nil
}

func Price(ctx context.Context, post domain.Post, shop domain.User, lastKnown int) int {
	c := controller{}
	${code("slog.InfoContext(")}	${code("report.Options{Fields").replace("err, ","context.Canceled, ")}	${code("price, err :=")}	return price
}

var tracker capture

type capture struct{ Count int }

func (c *capture) Capture(context.Context, error, []byte, report.Fields) { c.Count++ }

func Track(ctx context.Context) context.Context {
	${code("report.WithSubscriber(")}	return ctx
}

func Verbose() {
	${code("slog.SetDefault(")}}

func Tracked() int { return tracker.Count }
`)
  write("web/samples/samples_test.go",`package samples

import (
	"errors"
	"testing"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/report"
)

func TestReports(t *testing.T) {
	ctx := Track(t.Context())
	if Price(ctx, domain.Post{}, domain.User{}, 7) != 7 || Tracked() != 0 {
		t.Fatal("a warning reached the tracker")
	}
	cause := errors.New("away")
	if err := Wrap(cause); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	report.Send(ctx, cause, report.Options{Unhandled: true})
	if Tracked() != 1 {
		t.Fatal(Tracked())
	}
}
`)

  // The two pages, and an action that fails
  write("web/not_found.html","<p>No such page.</p>")
  write("web/failed.html","<p>That didn't work.</p>")
  write("web/error_pages.go",'package web\n\nimport _ "embed"\n\n'+code("go:embed not_found.html"))
  edit(routes,"web.App{",code("web.App{NotFound").trim().replace(/}$/,", "))
  const list=method(read(controller),"PostsController","Index")
  edit(controller,list,list.replace("{\n",'{\n\tif c.Request.URL.Query().Has("fail") {\n\t\treturn record.RowPage[domain.Post]{}, errors.New("private words")\n\t}\n'))
  if (!read(controller).includes('\t"errors"\n')) edit(controller,"import (\n",'import (\n\t"errors"\n')
  write("web/errors_test.go",`package web_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/blog/web"
)

func TestErrorPages(t *testing.T) {
	handler, err := web.Routes(requestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "https://blog.example"+path, nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		if handler.ServeHTTP(w, r); w.Code != status {
			t.Fatal(path, w.Code, w.Body)
		}
		return w
	}
	if w := get("/nowhere", 404); !strings.Contains(w.Body.String(), "No such page.") {
		t.Fatal(w.Body)
	}
	w := get("/posts?fail", 500)
	if !strings.Contains(w.Body.String(), "That didn't work.") || strings.Contains(w.Body.String(), "private") || w.Header().Get("X-Request-ID") == "" {
		t.Fatal(w.Header(), w.Body)
	}
}
`)
  sh("gofmt -w web && go vet ./web/... && go test -count=1 ./web/samples ./web -run 'TestReports|TestErrorPages'")
}
