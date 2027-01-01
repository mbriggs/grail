import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration}=tools(app,run)
  const code=pick(chapter("controllers",10))
  const posts="web/controllers/samples/posts_controller.go"
  const filters=text=>code(text).match(/web\.Filters\[\*\w+\]\{\n([^]*?)^\t\}\n\}/m)[1]
  const rest=text=>code(text).replace(/^func \(\*PostsController\) Filters[^]*?^}\n/m,"")

  write("domain/locked.go",'package domain\n\nimport "errors"\n\nvar ErrLocked = errors.New("locked")\n')
  sh("grail generate migration AddEditorToUsers editor:boolean")
  edit(migration("add_editor_to_users"),'"editor" BOOLEAN','"editor" BOOLEAN NOT NULL DEFAULT false')
  sh("grail db:migrate")
  write(posts,`package samples

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

`+code("type PostsController struct")+"\n"+code("const lookup")+"\n"+rest("{Rescue:")+"\n"+rest('{Skip: "sign_in"')+"\n"+code("c.Negotiate(")+"\n"+code(") timed(")+`
func (*PostsController) Filters() web.Filters[*PostsController] {
	return web.Filters[*PostsController]{
`+filters("{Rescue:")+filters('{Skip: "sign_in"')+`		{Around: (*PostsController).timed},
	}
}

func (c *PostsController) Show(ctx context.Context, id int64) (web.Response, error) {
	post, err := domain.Posts.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	before, _ := c.LastRead.Get(c.Request)
`+code("c.LastRead.Set(")+`	if before == post.ID {
		return web.RenderText("again", 200), nil
	}
	return web.RenderText("first", 200), nil
}

func (c *PostsController) Busy(context.Context) (web.Response, error) { return nil, domain.ErrLocked }
func (c *PostsController) Broken(context.Context) (web.Response, error) {
	c.Header().Set("X-Robots-Tag", "noindex")
	return web.Stream(func(w http.ResponseWriter) { http.Redirect(w, c.Request, "https://go.dev/", http.StatusSeeOther) }), nil
}
`)
  write("web/views/posts/lookup.html.grail","<p>No post named {{ data }}</p>\n{% FormTag(\"/samples/find\") do |f| %}{{ f.TextField(\"title\") }}{{ f.Submit(\"Find\") }}{% end %}\n")
  edit(posts,"\tcontrollers.ApplicationController\n","\tcontrollers.ApplicationController\n\tLastRead *web.EncryptedCookie[int64]\n")
  edit(posts,"(app controllers.ApplicationController) web.Actions {\n","(app controllers.ApplicationController, key []byte) web.Actions {\n\t"+code("NewEncryptedCookie").trim()+"\n\tif err != nil {\n\t\tpanic(err)\n\t}\n")
  edit(posts,"PostsController{ApplicationController: app}","PostsController{ApplicationController: app, LastRead: lastRead}")
  edit(posts,"c.LoadViews(index)","c.LoadViews(index, lookup)")
  edit(posts,"\t\tIndex:   index.Run,\n",`		Index:   index.Run,
		Show:    web.WithID((*PostsController).Show),
		Collection: web.Custom[*PostsController]{
			"POST find": (*PostsController).Find,
			"GET latest": (*PostsController).Latest,
			"GET busy": (*PostsController).Busy,
			"GET away": (*PostsController).Broken,
		},
`)
  write("web/controllers/samples/admin_controller.go",`package samples

import (
	"context"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/web"
)

`+code("type AdminController struct")+`
func (c *AdminController) loadAdmin(ctx context.Context) (web.Response, error) {
	var err error
	c.Admin, err = domain.Users.Find(ctx, c.DB, c.UserID)
	return nil, err
}

type DeskController struct{ AdminController }

func Desk(app controllers.ApplicationController) web.Actions {
	return web.BindActions(DeskController{AdminController{ApplicationController: app}}, web.Methods[*DeskController]{
		Show: func(c *DeskController, _ context.Context) (web.Response, error) { return web.RenderText(c.Admin.EmailAddress, 200), nil },
	})
}
`)
  edit("web/resources.go","\t// grail:resources\n",`	web.NewRoutes(mux).Resources("samples", "id", samples.Actions(app, make([]byte, 32)))
	web.NewRoutes(mux).Resource("desk", samples.Desk(app))
	// grail:resources
`)
  edit("web/resources.go",'\t"example.com/blog/web/controllers/posts"\n','\t"example.com/blog/web/controllers/posts"\n\t"example.com/blog/web/controllers/samples"\n')
  const test=code("webtest.New(")
  write("web/samples_test.go",`package web_test

import (
	"net/url"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSamples(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	`+test.trim().split("\n").join("\n\t")+`
	ada := signedIn(t, db, client, "ada@example.org")
	path := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {"Herons"}, "post[body]": {"Two."}}, 303).Header().Get("Location")
	id := strings.TrimPrefix(path, "/posts/")
	client.Get("/samples", 200)
	webtest.AssertRedirect(t, client.Get("/samples/latest", 302), "/session/new?return_to=%2Fsamples%2Flatest")
	client.Get("/desk", 302)
	webtestBody(t, ada.Get("/desk", 200).Body.String(), "ada@example.org")
	ada.Get("/samples/latest", 403)
	if _, err := db.Exec(t.Context(), "UPDATE users SET editor = true"); err != nil {
		t.Fatal(err)
	}
	webtest.AssertRedirect(t, ada.Get("/samples/latest", 302), path)
	webtest.AssertRedirect(t, ada.Get("/samples/busy", 302), "/posts")
	if got := ada.Get("/samples/away", 303).Header(); got.Get("Location") != "https://go.dev/" {
		t.Fatal(got)
	}
	webtestBody(t, client.Get("/samples/"+id, 200).Body.String(), "first")
	webtestBody(t, client.Get("/samples/"+id, 200).Body.String(), "again")
	client.Get("/samples/98765", 404)
	page := ada.Get("/posts/new", 200)
	send := func(action string, values url.Values, status int) string {
		values.Set("authenticity_token", webtest.Token(t, page))
		response := ada.Post(action, values, status)
		return response.Header().Get("Location") + response.Body.String()
	}
	webtestBody(t, send("/samples/find", url.Values{"title": {"Herons"}}, 303), path)
	webtestBody(t, send("/samples/find", url.Values{"title": {"Gulls"}}, 422), "No post named Gulls")
	send("/samples/find", url.Values{}, 400)
	send("/samples/"+id, url.Values{"_method": {"DELETE"}}, 303)
	if n, err := domain.Posts.Count(t.Context(), db); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func webtestBody(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("no %q in %s", want, got)
	}
}
`)
  sh("gofmt -w web domain && go vet ./... && go test -count=1 ./web")
}
