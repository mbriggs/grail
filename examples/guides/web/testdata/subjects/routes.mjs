import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("routes",23))
  const posts="web/controllers/posts/posts_controller.go", base="web/controllers/application_controller.go"
  const resources="web/resources.go", routes="web/routes.go"
  const indent=(text,by="\t")=>text.trimEnd().split("\n").map(line=>line && by+line).join("\n")+"\n"

  // The blog's own routes
  edit(resources,'\tweb.NewRoutes(mux).Resources(pathPosts, "id", posts.Actions(app, pathPosts))\n',indent(code('"id", posts.Actions(app, "posts")')))
  edit(resources,'\tconst pathPosts = "posts"\n',"")
  edit(posts,'c.Paths = web.Paths("/" + collection)',code('c.Paths = web.Paths("/posts")').trim())
  edit(posts,"collection string","_ string")
  const custom=code('"POST import"')
  assert.ok(read(posts).includes(custom.split("\n")[1].trim().replace(/: +/,": ").replace('"POST publish": ','"POST publish":                 ')),"publish")
  edit(posts,"\t\tMember: web.Custom[*PostsController]{\n",indent(custom.slice(custom.indexOf("Collection:")),"\t\t")+"\t\tMember: web.Custom[*PostsController]{\n")
  write(posts,read(posts)+"\nfunc (c *PostsController) Import(context.Context) (web.Response, error) { return web.Head(204), nil }\n")
  const index=method(read(posts),"PostsController","Index")
  edit(posts,index,index.replace("\treturn ","\tposts := c.visible()\n"+indent(code('Get("order")')).replace("posts = ","return ").replace("Asc())","Asc()).ReadPage(ctx, c.DB, c.PageNumber(), 50)")+"\treturn ").replace("\tposts := c.visible()\n","\tposts := c.visible()\n"))
  write(base,read(base)+"\n"+code("PostPaths()"))
  edit("web/views/layouts/application.html.grail","\t<main>\n",code("LinkToUnlessCurrent(")+"\t<main>\n")
  write("web/views/posts/index.html.grail",code("PathWith(")+read("web/views/posts/index.html.grail"))
  const show=read("web/views/posts/show.html.grail")
  for (const line of (code('"Delete"')+code('"Publish"')).trim().split("\n")) assert.ok(show.includes(line.match(/view\.Paths.*?(?=, method|\) \}\})/)[0]),line)
  const home=read(routes).match(/^\tmux\.HandleFunc\("GET \/\{\$\}"[^]*?^\t\}\)\n/m)
  edit(routes,home[0],indent(code("RedirectHandler(")))
  edit(routes,"\tpublic := http.NewServeMux()\n","\tpublic := http.NewServeMux()\n"+indent(code("StatusMovedPermanently")))

  // The other shapes, on a mux of their own
  write("web/controllers/samples/samples.go",`package samples

import (
	"context"
	"net/http"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/web"
)

type resource func(controllers.ApplicationController) web.Actions

type overview struct{}

func (overview) Custom(string) http.HandlerFunc { return text(controllers.ApplicationController{}).Show }

type overviews struct{}

func (overviews) Actions(controllers.ApplicationController) overview { return overview{} }

func (r resource) Actions(app controllers.ApplicationController, _ ...string) web.Actions { return r(app) }

type CommentsController struct{ controllers.ApplicationController }

func (*CommentsController) Filters() web.Filters[*CommentsController] {
	return web.Filters[*CommentsController]{{Skip: "sign_in"}}
}

func (c *CommentsController) Show(ctx context.Context, id int64) (web.Response, error) {
${indent(code("web.PathID(c.Request"))}${indent(code("r.PostID.Eq(post)"))}	if err != nil {
		return nil, err
	}
	return web.RenderText(comment.Body, 200), nil
}

func (c *CommentsController) Token(ctx context.Context) (web.Response, error) {
${indent(code('PathValue("token")'))}	if err != nil {
		return nil, err
	}
	return web.RenderText(row.Email, 200), nil
}

func comment(app controllers.ApplicationController) web.Actions {
	return web.BindActions(CommentsController{app}, web.Methods[*CommentsController]{
		${code("(*CommentsController).Show), //").trim()}
	})
}

func text(controllers.ApplicationController) web.Actions {
	return web.Actions{Show: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path)) }}
}

func Nested(mux *http.ServeMux, app controllers.ApplicationController) {
	comments, reports := resource(comment), overviews{}
${indent(code('Scope("posts/{post_id}")'))}${indent(code('"reports/overview"'))}	sessions := text(app)
${indent(code('Resource("session"'))}}

func Admin(mux *http.ServeMux, app controllers.ApplicationController) {
	posts, users := resource(text), resource(text)
${indent(code('Scope("admin")'))}	actions := web.BindActions(CommentsController{app}, web.Methods[*CommentsController]{Show: (*CommentsController).Token})
	token := "a b"
${indent(code('subscribers.Path(token)'))}	if err != nil || address != "/subscribers/a%20b" {
		panic(address)
	}
}
`)
  write("web/samples_test.go",`package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"example.com/blog/web/controllers"
	"example.com/blog/web/controllers/samples"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSamples(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	guest := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, guest, "ada@example.org")
	var paths []string
	for _, title := range []string{"Herons", "Egrets"} {
		path := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {title}, "post[body]": {"Two."}}, 303).Header().Get("Location")
		paths = append(paths, path)
	}
	ada.Press(paths[0], "Publish", nil, 303)
	ada.Press(paths[1], "Publish", nil, 303)
	body := guest.Get("/posts?order=oldest", 200).Body.String()
	if strings.Index(body, "Herons") > strings.Index(body, "Egrets") || !strings.Contains(body, \`href="/posts?order=oldest"\`) || !strings.Contains(body, \`href="/session"\`) {
		t.Fatal(body)
	}
	webtest.AssertRedirect(t, guest.Get("/", 302), "/posts")
	webtest.AssertRedirect(t, guest.Get("/articles/7", 301), "/posts/7")
	guest.Get("/articles/zero", 404)
	guest.Get("/nowhere", 404)
	client := guest
	_ = client
	client.Get("/posts/zero", 404)
	guest.AssertRoutes(guest.Get(paths[0], 200))

	c := domain.Comments
	first, _ := strings.CutPrefix(paths[0], "/posts/")
	post, err := domain.Posts.Where(domain.Posts.Title.Eq("Herons")).Take(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(t.Context(), db, c.PostID.Set(post.ID), c.Author.Set("Ben"), c.Body.Set("Lovely")); err != nil {
		t.Fatal(err)
	}
	app := controllers.ApplicationController{DB: db}
	nested, admin := http.NewServeMux(), http.NewServeMux()
	samples.Nested(nested, app)
	samples.Admin(admin, app)
	for _, test := range []struct {
		mux        *http.ServeMux
		path, want string
		status     int
	}{
		{nested, "/posts/" + first + "/comments/1", "Lovely", 200},
		{nested, "/posts/98765/comments/1", "", 404},
		{nested, "/posts/" + first + "/comments/0", "", 404},
		{nested, "/session", "/session", 200},
		{admin, "/admin/posts/1", "/admin/posts/1", 200},
		{admin, "/admin/users/1", "/admin/users/1", 200},
		{nested, "/reports/overview", "/reports/overview", 200},
		{admin, "/subscribers/nobody", "", 404},
	} {
		w := httptest.NewRecorder()
		test.mux.ServeHTTP(w, httptest.NewRequest("GET", test.path, nil))
		if w.Code != test.status || !strings.Contains(w.Body.String(), test.want) {
			t.Errorf("%s: %d %s", test.path, w.Code, w.Body)
		}
	}
}
`)
  sh("gofmt -w web && go vet ./web/... && go test -count=1 ./web")
  const list=code("grail routes\n").trim().split("\n")
  assert.match(sh(list[0]),/POST +\/posts\/import/)
  assert.match(sh(list[1]),/PUT +\/posts\/\{id\}/)
}
