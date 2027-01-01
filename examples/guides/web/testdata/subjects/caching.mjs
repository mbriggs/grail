import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("caching",16))
  const posts="web/controllers/posts/posts_controller.go", index="web/views/posts/index.html.grail"
  const imports=(path,...names)=>edit(path,"import (\n","import (\n"+names.map(name=>JSON.stringify(name)+"\n").join(""))

  write("web/queries_test.go",code("func TestPostsQueries"))
  sh("go test -count=1 ./web -run TestPostsQueries")

  write("domain/queries.sql",code("MostDiscussed :many"))
  sh(code("generate install cache"))
  edit(posts,"\tcontrollers.ApplicationController\n","\tcontrollers.ApplicationController\n"+code("Discussed cache.Values"))
  edit(posts,'\tc.Heading = "Posts"\n','\tc.Heading = "Posts"\n'+code("store := cache.Store"))
  edit(posts,method(read(posts),"PostsController","Index"),code("type IndexPage"))
  imports(posts,"github.com/mbriggs/grail/cache","github.com/mbriggs/grail/report")
  edit(index,"{% for row in data.Rows %}","{% for row in data.Posts.Rows %}")
  edit(index,"PageLinks(data)","PageLinks(data.Posts)")
  write(index,read(index)+code("Most discussed"))
  const destroy="\t_, err := domain.Posts.DestroyWhere(ctx, c.DB, c.own(), id)\n"
  edit(posts,destroy,destroy+code('Delete(ctx, "top")'))
  sh("gofmt -w web && grail lint && go test -count=1 ./web")

  write(posts,read(posts)+"\n"+code("func cardKey")+"\n"+code("type CardHelper")+"\n"+code(") Text("))
  write("web/views/posts/_card.html.grail",code("view.Excerpt(data)"))
  edit(posts,"c.LoadViews(index, ","c.LoadViews(index, card, ")
  edit(posts,"type IndexPage struct {\n","type IndexPage struct {\n\tCards template.HTML\n")
  edit(posts,"\tkeep := cache.",code("card.Collection")+"\tkeep := cache.")
  edit(posts,"IndexPage{Posts: posts,","IndexPage{Cards: html, Posts: posts,")
  imports(posts,"crypto/sha256","fmt","html/template","io","github.com/mbriggs/grail/cache/memory","github.com/mbriggs/grail/richtext")
  const list=read(index).match(/<ul>[^]*<\/ul>\n/)
  assert.ok(list,"the list of posts")
  edit(index,list[0],"<ul>{{ data.Cards }}</ul>\n")
  const publish=read(posts).match(/^\t+"POST publish".*\n/m)
  edit(posts,publish[0],publish[0]+'\t\t\t"GET text": web.WithID((*PostsController).Text),\n')
  edit(posts,'Only: []string{"Index", "Show", ','Only: []string{"GET text", "Index", "Show", ')

  write("web/feed.go",code("func feed("))
  const assets='\tpublic.Handle("GET /assets/{name...}", assets)\n'
  edit("web/routes.go",assets,assets+code("GET /feed.json"))
  imports("web/routes.go","cmp")
  write("web/caching_test.go",code("func TestCaching"))
  write("web/discussed_test.go",`package web_test

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestDiscussedAndFeed(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")
	var paths []string
	for _, title := range []string{"Herons", "Egrets"} {
		post := url.Values{"post[title]": {title}, "post[body]": {"Two."}}
		path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
		ada.Press(path, "Publish", nil, 303)
		reader.Submit(path, path+"/comments", url.Values{"comment[author]": {"Cy"}, "comment[body]": {"Hm."}}, 303)
		paths = append(paths, path)
	}
	discussed := func() string {
		_, list, _ := strings.Cut(reader.Get("/posts", 200).Body.String(), "Most discussed")
		return list
	}
	if list := discussed(); !strings.Contains(list, "Herons") || !strings.Contains(list, "Egrets") {
		t.Fatal(list)
	}
	late := url.Values{"post[title]": {"Cranes"}, "post[body]": {"Three."}}
	ada.Submit(paths[0]+"/edit", paths[0], late, 303)
	if !strings.Contains(discussed(), "Herons") {
		t.Fatal("the list wasn't stored")
	}
	ada.Press(paths[0], "Delete post", nil, 303)
	if list := discussed(); strings.Contains(list, "Herons") || !strings.Contains(list, "Egrets") {
		t.Fatal(list)
	}

	feed := reader.Get("/feed.json", 200)
	if got := feed.Header().Get("Cache-Control"); got != "public, max-age=300, stale-while-revalidate=3600" {
		t.Fatal(got)
	}
	webtest.AssertText(t, ada.Get("/posts", 200), "Egrets")
	if body := feed.Body.String(); !strings.Contains(body, "https://blog.example.org"+paths[1]) || strings.Contains(body, "Cranes") {
		t.Fatal(body)
	}
	r := httptest.NewRequest("GET", "/feed.json", nil)
	r.Header.Set("If-None-Match", feed.Header().Get("ETag"))
	reader.Do(r, 304)
}
`)
  sh("gofmt -w web && grail lint && go vet ./... && go test -count=1 ./web ./domain/...")
}
