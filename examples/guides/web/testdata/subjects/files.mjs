import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("files",20))
  const input="domain/post/input.go", posts="web/controllers/posts/posts_controller.go", resources="web/resources.go"
  const show="web/views/posts/show.html.grail", sweep="domain/sweep_covers_job.go"
  const imports=(path,...names)=>edit(path,"import (\n","import (\n"+names.map(name=>JSON.stringify(name)+"\n").join(""))

  sh(code("AddCoverToPosts"))
  write("covers/covers.go",code("package covers"))
  edit(input,"type Input struct {\n","type Input struct {\n"+code("Cover    *multipart.FileHeader"))
  edit(input,"\trow.Body = in.Body\n\treturn row\n","\trow.Body = in.Body\n"+code("row.CoverKey = in.CoverKey")+"\treturn row\n")
  imports(input,"mime/multipart")

  edit(posts,'var postFields = web.RecordForm[domain.Post, post.Input]("post")\n',code("var postColumns"))
  edit(posts,"\tf.AddErrors(in.Validate())\n","\tf.AddErrors(in.Validate())\n"+code("covers.Store(ctx, photo)"))
  write(posts,read(posts)+"\n"+code("// Cover follows the post."))
  edit(posts,"\t\tMember: web.Custom[*PostsController]{\n","\t\tMember: web.Custom[*PostsController]{\n"+code('"GET cover": web.WithID')+'"DELETE cover": web.WithID((*PostsController).RemoveCover),\n')
  write(posts,read(posts)+"\n"+code(") RemoveCover("))
  const form="web/views/posts/edit.html.grail"
  write(form,read(form)+code("Remove the cover"))
  edit(posts,'{Skip: "sign_in", Only: []string{"Index", "Show", "POST comments"}},\n',code('{Skip: "sign_in"'))
  imports(posts,"errors","net/http","example.com/blog/covers","github.com/mbriggs/grail/model","github.com/mbriggs/grail/storage")

  edit(resources,"\treturn web.FormProtection{SessionCookie: controllers.SessionCookie}, nil\n",code("MaxMultipartBytes:"))
  imports(resources,"example.com/blog/covers")
  edit(show,"\t<h2>{{ data.Title }}</h2>\n","\t<h2>{{ data.Title }}</h2>\n"+code("data.CoverKey != nil"))

  sh(code("SweepCovers --every"))
  edit(sweep,method(read(sweep),"SweepCoversJob","Run"),code("disk.Sweep(yesterday"))
  imports(sweep,"time","example.com/blog/covers")
  for (const path of ["domain/sweep_covers_job_test.go","cmd/worker/domain_sweep_covers_job_test.go"]) {
    const start=read(path).match(/^func Test\w+\(t \*testing\.T\) \{\n/m)
    assert.ok(start,path)
    edit(path,start[0],start[0]+code("t.Setenv("))
  }
  write("domain/covers_test.go",sweepTest)
  write("covers/examples_test.go",examples(code("storage.OpenUpload")))
  write("web/covers_test.go",code("func TestCover"))
  write("web/remove_cover_test.go",removeTest)
  sh("gofmt -w covers domain web cmd && bin/grail lint && go vet ./covers ./domain/... ./web/... ./cmd/...")
  sh(code("go test ./domain ./web ./cmd/worker"))
  sh('export GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3"\n'+code("grail db:backup"))
}

const sweepTest=`package domain_test

import (
	"os"
	"testing"
	"time"

	"example.com/blog/covers"
	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
)

func TestSweepKeepsCovers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("COVERS_DIR", dir)
	ctx, db := t.Context(), testapp.Records(t)
	old := time.Now().AddDate(0, 0, -2)
	disk, err := covers.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Root.Close()
	reserve := func(at time.Time) string {
		t.Helper()
		key, err := disk.Reserve()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir+"/"+key, at, at); err != nil {
			t.Fatal(err)
		}
		return key
	}
	used, replaced, recent := reserve(old), reserve(old), reserve(time.Now())
	p := domain.Posts
	if _, err := p.Create(ctx, db, p.Title.Set("Herons"), p.Body.Set("Two."), p.CoverKey.Set(used)); err != nil {
		t.Fatal(err)
	}
	if err := (domain.SweepCoversJob{DB: db}).Run(ctx, 1, domain.SweepCoversArgs{}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{used: true, replaced: false, recent: true} {
		if _, err := os.Stat(dir + "/" + key); (err == nil) != want {
			t.Error(key, err)
		}
	}
}
`

// The guide shows this one without a place to put it, so only compile it.
const examples=other=>`package covers

import (
	"mime/multipart"

	"github.com/mbriggs/grail/storage"
)

func otherFile(in struct{ Cover *multipart.FileHeader }) (any, error) {
${other}	return kind, err
}

var _ = otherFile
`

const removeTest=`package web_test

import (
	"fmt"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRemoveCover(t *testing.T) {
	ctx, db := t.Context(), requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada, ben := signedIn(t, db, reader, "ada@example.org"), signedIn(t, db, reader, "ben@example.org")
	user, err := domain.Users.Where(domain.Users.EmailAddress.Eq("ada@example.org")).First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Posts
	post, err := p.Create(ctx, db, p.Title.Set("Herons"), p.Body.Set("Two."), p.UserID.Set(user.ID), p.CoverKey.Set("key"))
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/posts/%d", post.ID)
	has := func(want bool) {
		t.Helper()
		if row, err := p.Find(ctx, db, post.ID); err != nil || (row.CoverKey != nil) != want {
			t.Fatal(row.CoverKey, err)
		}
	}
	form := ben.FormValues(ben.Get("/posts/new", 200), "/posts", nil)
	form.Set("_method", "DELETE")
	ben.Post(path+"/cover", form, 404)
	has(true)
	ada.Press(path+"/edit", "Remove the cover", nil, 303)
	has(false)
}
`
