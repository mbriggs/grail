// Runs the code of the subject guides in the finished blog.
import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync} from "node:fs"
import {join} from "node:path"

const check="if err != nil { t.Fatal(err) }\n"
const want=(condition,message)=>`if !(${condition}) { t.Fatal(${JSON.stringify(message)}) }\n`
const imports={
  "context":"context", "crypto/rand":"rand", "database/sql":"sql", "errors":"errors", "fmt":"fmt",
  "strings":"strings", "testing":"testing", "time":"time",
  "example.com/blog/domain":"domain", "example.com/blog/internal/testapp":"testapp",
  "github.com/mbriggs/grail/arel":"arel", "github.com/mbriggs/grail/record":"record",
}

function tools(app,run) {
  const at=path=>join(app,path)
  const found=name=>readdirSync(at("db/migrate")).filter(file=>file.endsWith("_"+name+".sql"))
  return {
    at,
    sh:script=>run(app,script),
    write:(path,text)=>writeFileSync(at(path),text),
    read:path=>readFileSync(at(path),"utf8"),
    edit(path,from,to) {
      const parts=readFileSync(at(path),"utf8").split(from)
      assert.equal(parts.length,2,path+": "+from)
      writeFileSync(at(path),parts.join(to))
    },
    migration(name) {
      assert.equal(found(name).length,1,name)
      return "db/migrate/"+found(name)[0]
    },
    sql:text=>execFileSync("sqlite3",[at("db/development.sqlite3"),"PRAGMA foreign_keys=ON; "+text],{encoding:"utf8",stdio:"pipe"}).trim(),
    fails(script,message) {
      let output
      try { output=execFileSync("sh",["-ec",script+" 2>&1"],{cwd:app,encoding:"utf8"}) }
      catch(error) { assert.ok(error.stdout.includes(message),"expected "+message+"\n"+error.stdout); return }
      assert.fail("expected a failure from "+script+"\n"+output)
    },
  }
}

// Each case is the body of one test. Its imports follow from what it uses.
function tests(folder,app,setup,cases,extra) {
  mkdirSync(join(app,folder),{recursive:true})
  const file=(name,body)=>{
    const used=Object.entries(imports).filter(([,name])=>new RegExp("(?<![\\w.\"])"+name+"\\.").test(body))
    const other=body.includes("form.Input") ? 'form "example.com/blog/domain/post"\n' : ""
    writeFileSync(join(app,folder,name+"_test.go"),
      "package tries\n\nimport (\n"+used.map(([path])=>JSON.stringify(path)+"\n").join("")+other+")\n\n"+body)
  }
  for (const [name,body] of Object.entries(cases)) file(name,`func Test_${name}(t *testing.T) {\n${setup}${body}}\n`)
  file("shared",extra)
}

export function checkRecords(app,{chapter,run}) {
  const {at,sh,edit,migration}=tools(app,run)
  const [start,runTry,create,draft,missing,update,save,destroy,mine,rules,transaction,counter,lookup,insert,upsert,clean]=chapter("save-records",16)
  sh("bin/grail generate migration AddViewsToPosts views:bigint && bin/grail generate migration CreateTags name:string:uniq color:string")
  edit(migration("add_views_to_posts"),'"views" INTEGER;','"views" INTEGER NOT NULL DEFAULT 0;')
  edit(migration("create_tags"),'"name" TEXT,',"\"name\" TEXT NOT NULL,")
  edit(migration("create_tags"),'"color" TEXT,',"\"color\" TEXT NOT NULL DEFAULT 'gray',")
  sh("bin/grail db:migrate")
  writeFileSync(at("domain/try_test.go"),start)
  sh(runTry)

  const marker="\t// Try things here.\n"
  assert.ok(start.includes(marker))
  const setup=start.slice(start.indexOf("func TestTry"),start.indexOf(marker)).split("\n").slice(1).join("\n")+"\n_ = post\n"
  const author="userID, err := user(ctx, db)\n"+check
  tests("domain/tries",app,setup,{
    create:"{\n"+create+check+"_ = post\n}\n"+draft+check+want('saved.ID != post.ID && saved.Title == "Kingfishers"',"new row")
      +'if _, err := domain.Posts.Save(ctx, db, domain.Post{}); err == nil { t.Fatal("saved a plain literal") }\n'
      +'if again, err := domain.Posts.Save(ctx, db, draft); err != nil || again.ID == saved.ID { t.Fatal("a draft saved twice makes two rows", err) }\n',
    missing:"id := int64(99)\n"+missing.replace("post, err :=","_, err =").replace("// There's no such post.","return")+'t.Fatal("found it")\n',
    update:update+check+want('post.Title == "Three herons"',"update")+save+check
      +want('saved.Title == "Four herons" && !domain.Posts.Changes(saved).Any()',"save"),
    destroy:destroy+check+destroy+want("errors.Is(err, sql.ErrNoRows)","deleted twice"),
    mine:author+mine+want("errors.Is(err, sql.ErrNoRows)","deleted someone else's post"),
    rules:author+rules.replace("post.Input","form.Input").replace("_, err := in","_, err = in")+want('err != nil && strings.Contains(err.Error(), "Title is required")',"rules"),
    transaction:transaction+check+"post, err = domain.Posts.Find(ctx, db, post.ID)\n"+check+want("post.PublishedAt != nil","transaction"),
    counter:counter+check+want("post.Views == 1","counter"),
    lookup:lookup+check+want('created && tag.Color == "gray"',"made")
      +"tag, created, err = domain.Tags.FindOrCreate(ctx, db, record.Lookup[domain.Tag]{Match: birds})\n"+check+want('!created && tag.Name == "birds"',"found"),
    insert:'emails := []string{"a@example.org", "b@example.org", "a@example.org"}\n'+insert+check+want("len(added) == 2","added"),
    upsert:'if _, err := domain.Tags.Create(ctx, db, domain.Tags.Name.Set("birds"), domain.Tags.Color.Set("red")); err != nil { t.Fatal(err) }\n{\n'+upsert+check+"}\n"
      +"colors, err := record.Pluck(ctx, db, domain.Tags.Color.SelectFrom(domain.Tags.Order(domain.Tags.Name.Asc())))\n"+check+want('len(colors) == 2 && colors[0] == "green"',"changed"),
    clean:clean+check+want("count == 0","a new post isn't old"),
    // Two people who edit different fields both keep their change.
    fields:"ada, err := domain.Posts.Find(ctx, db, post.ID)\n"+check+"ben, err := domain.Posts.Find(ctx, db, post.ID)\n"+check
      +'ada.Title, ben.Body = "T", "B"\nif _, err := domain.Posts.Save(ctx, db, ada); err != nil { t.Fatal(err) }\nlast, err := domain.Posts.Save(ctx, db, ben)\n'+check+want('last.Title == "T" && last.Body == "B"',"lost a change"),
  },`func user(ctx context.Context, db record.DB) (int64, error) {
	u, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set("ada@example.org"), domain.Users.PasswordDigest.Set("x"))
	return u.ID, err
}
`)
  sh("gofmt -w domain/tries && go test -count=1 ./domain/tries")
  rmSync(at("domain/tries"),{recursive:true})
}

export function checkQueries(app,{chapter,run}) {
  const {at,sh,write}=tools(app,run)
  const [build,visible,scope,page,preload,other,counts,pluck,each,batches,text]=chapter("find-records",11)
  write("domain/find.go",'package domain\n\nimport "github.com/mbriggs/grail/record"\n\n'+scope)
  const all=query=>"posts, err := "+query+".All(ctx, db)\n"+check
  tests("domain/tries",app,"ctx, db := t.Context(), testapp.Records(t)\np, ada := domain.Posts, seed(t, db)\n_, _, _ = ctx, p, ada\n",{
    build:build.replace("p := domain.Posts\n","")+check+want('len(posts) == 2 && posts[0].Title == "Kingfisher"',"newest first"),
    one:`none := p.Where(p.Title.Eq("none"))
for _, read := range []func(context.Context, record.DB) (*domain.Post, error){none.First, none.Take, none.Sole} {
	if _, err := read(ctx, db); !errors.Is(err, sql.ErrNoRows) { t.Fatal(err) }
}
if _, err := p.Sole(ctx, db); !errors.Is(err, record.ErrTooManyRows) { t.Fatal(err) }
`,
    visible:visible+all("visible")+want("len(posts) == 3","own drafts too"),
    // A post without an author is neither Ada's nor someone else's.
    missing:all("p.Where(p.UserID.Ne(ada))")+want("len(posts) == 0","null"),
    nulls:all("p.Order(p.PublishedAt.Desc().NullsLast(), p.ID.Asc())")+want('posts[2].Title == "Draft"',"nulls last"),
    page:'search, number := "ER", int64(9)\n'+page.replace("return nil, err","t.Fatal(err)")+check+want("len(posts) == 2 && page.Number == 1 && page.Pages == 1","page"),
    preload:preload+check+want("len(posts) == 2 && posts[0].User == nil && posts[1].User != nil","author"),
    comments:all("p.Order(p.ID.Asc()).Preload(p.Comments)")+want("len(posts[0].Comments) == 2","comments"),
    other:other+check+want("len(posts) == 1","one post, though Cy wrote twice"),
    counts:counts+check+want('counts["drafts"] == 1 && counts["published"] == 1',"counts")+pluck+check+want('len(titles) == 3 && titles[0] == "Draft"',"titles"),
    each:"file := &strings.Builder{}\nvar err error\n"+each+check+want('file.String() == "a@example.org\\n"',"every subscriber"),
    batches:"var err error\n"+batches+check+all("p.Where(p.UserID.Eq(ada))")+want("len(posts) == 2","batches"),
    text:"published := p.Where(p.PublishedAt.IsNotNull())\n"+text+check+want('strings.Contains(text, "published_at") && len(args) == 0',"SQL"),
  },`func seed(t *testing.T, db record.DB) int64 {
	ctx, p, c := t.Context(), domain.Posts, domain.Comments
	user, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set("ada@example.org"), domain.Users.PasswordDigest.Set("x"))
	${check}
	heron, err := p.Create(ctx, db, p.Title.Set("Heron"), p.Body.Set("b"), p.UserID.Set(user.ID), p.PublishedAt.Set(time.Now().Add(-time.Hour)))
	${check}
	_, err = p.Create(ctx, db, p.Title.Set("Kingfisher"), p.Body.Set("b"), p.PublishedAt.Set(time.Now()))
	${check}
	_, err = p.Create(ctx, db, p.Title.Set("Draft"), p.Body.Set("b"), p.UserID.Set(user.ID))
	${check}
	for range 2 {
		_, err = c.Create(ctx, db, c.PostID.Set(heron.ID), c.Author.Set("Cy"), c.Body.Set("hi"))
		${check}
	}
	_, err = domain.Subscribers.Create(ctx, db, domain.Subscribers.Email.Set("a@example.org"), domain.Subscribers.Token.Set("t"))
	${check}
	return user.ID
}
`)
  sh("gofmt -w domain && go test -count=1 ./domain/tries")
  rmSync(at("domain/tries"),{recursive:true})
}

export function checkDatabase(app,{chapter,run}) {
  const {at,sh,write,read,edit,migration,sql,fails}=tools(app,run)
  const [add,added,apply,rename,tags,table,index,join,backfill,rebuild,back,prepare,test,concurrent]=chapter("database",14)
  const post="'2026-01-01','2026-01-01'"
  const count=()=>sql("SELECT count(*) FROM comments")
  sql(`DELETE FROM posts; INSERT INTO posts(id,title,body,created_at,updated_at) VALUES (1,'Herons','x',${post}); INSERT INTO comments(post_id,author,body,created_at,updated_at) VALUES (1,'Cy','hi',${post})`)

  // The rebuild has the columns of the finished blog, so it goes first.
  sh("bin/grail generate migration RequireAuthor")
  const require=migration("require_author")
  write(require,rebuild)
  fails("bin/grail db:migrate","NOT NULL constraint failed")
  sql("UPDATE posts SET user_id=(SELECT min(id) FROM users)")
  const swap="DROP TABLE posts;\nALTER TABLE new_posts RENAME TO posts;\n"
  assert.ok(rebuild.includes(swap))
  write(require,rebuild.replace(swap,"ALTER TABLE posts RENAME TO old_posts;\nALTER TABLE new_posts RENAME TO posts;\nDROP TABLE old_posts;\n"))
  fails("bin/grail db:migrate","old_posts")
  write(require,rebuild)
  sh("bin/grail db:migrate")
  assert.equal(count(),"1","the rebuild kept the comment")
  fails("go build ./...","UserID")
  edit("domain/post/input.go","row.UserID = &in.UserID","row.UserID = in.UserID")
  edit("web/controllers/posts/posts_controller.go","return post.UserID != nil && *post.UserID == c.UserID","return post.UserID == c.UserID")
  sh("go build ./...")
  fails(back,"")

  sh(add)
  assert.equal(read(migration("add_subtitle_to_posts")).trim(),added.trim())
  sh(apply)
  sh("bin/grail generate migration RenameSubtitle")
  write(migration("rename_subtitle"),rename)
  sh("bin/grail db:migrate && grep -q Standfirst domain/records.gen.go && bin/grail db:generate --check")

  sh(tags)
  const created=read(migration("create_tags"))
  write(migration("create_tags"),table+index+"\n"+created.slice(created.indexOf("---- create above")))
  sh(join)
  sh("bin/grail db:migrate:redo")
  for (const values of ["(name,created_at,updated_at) VALUES ('',1,1)","(created_at,updated_at) VALUES (1,1)"]) {
    assert.throws(()=>sql("INSERT INTO tags"+values),/constraint failed/)
  }

  sh("bin/grail generate migration AddEditedAtToPosts edited_at:datetime")
  write(migration("add_edited_at_to_posts"),backfill)
  sh("bin/grail db:migrate")
  assert.equal(sql("SELECT count(edited_at) FROM posts"),"1")

  sh("bin/grail generate migration AddPinnedToPosts pinned:boolean && bin/grail db:migrate")
  sh(back)
  assert.match(sh("bin/grail db:migrate:status"),/^down .*add_pinned_to_posts/m)
  sh("bin/grail db:migrate")

  write("db/seeds.sql",`INSERT INTO tags(name,created_at,updated_at) VALUES ('birds',${post}) ON CONFLICT DO NOTHING;`)
  for (const suffix of ["","-wal","-shm"]) rmSync(at("db/development.sqlite3"+suffix),{force:true})
  sh(prepare)
  sh(prepare)
  sh("bin/grail db:seed")
  assert.equal(sql("SELECT count(*) FROM tags"),"1")

  // These two need PostgreSQL. Only check their form here.
  assert.ok(test.includes("GRAIL_APP_TEST_URL"))
  assert.equal(concurrent.match(/tern: disable-tx/g).length,2)
}

export function checkForms(app,{chapter,run}) {
  const {at,sh,read,write,edit,migration}=tools(app,run)
  const [input,page,save,addSummary,summary,applySummary,longest,shortest,addCategory,category,applyCategory,
    choices,saveAll,notify,message,send,rows,search,remove,test]=chapter("forms",20)
  const domain="domain/post/input.go", controller="web/controllers/posts/posts_controller.go"
  const views=["new","edit"].map(name=>"web/views/posts/"+name+".html.grail")

  // The page starts by showing what the scaffold wrote.
  assert.ok(read(domain).includes(input),"the blog's input")
  const plain=text=>text.replace(/^\t+/gm,"")
  assert.ok(plain(read(controller)).includes(plain(save)),"the blog's save")
  for (const view of views) assert.ok(read(view).includes(page),view)

  sh(addSummary)
  sh(addCategory)
  edit(migration("create_categories"),'"name" TEXT,','"name" TEXT NOT NULL,')
  edit(migration("add_category_to_posts"),'"category_id" INTEGER NOT NULL','"category_id" INTEGER')
  sh("bin/grail db:migrate")
  const body='\tBody   string `form:"body" label:"Body" control:"textarea"`\n'
  edit(domain,body,body+summary+category+"\tNotify bool\n")
  edit(domain,"\trow.Body = in.Body\n","\trow.Body = in.Body\n"+applySummary+applyCategory)
  const last='\terrs.Require(domain.Posts.Body, in.Body, "Body is required.")\n'
  edit(domain,last,last+longest+shortest)
  write(domain,read(domain).replace(/func \(in Input\) Save\([^]*?^}\n/m,()=>saveAll))
  edit(controller,"var postForms = web.FormPages(\"posts\", (*PostsController).find, postFields)\n",choices)
  edit(controller,'var postFields = web.RecordForm[domain.Post, post.Input]("post")\n',notify)
  edit(controller,"import (\n",'import (\n"net/http"\n')
  for (const view of views) edit(view,page,rows)
  edit(views[1],'{{ f.Row("category_id") }}\n','{{ f.Row("category_id") }}\n\t{{ f.Row("notify") }}\n')
  edit("web/views/posts/show.html.grail",'{{ ButtonTo("Delete post", view.Paths.Show(data.ID), method: "delete") }}',remove.trim())
  sh("gofmt -w domain web && bin/grail lint")
  write("web/post_form_test.go",test)
  write("web/post_choices_test.go",`package web_test

import (
	"net/url"
	"strconv"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPostChoices(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	birds, err := domain.Categories.Create(t.Context(), db, domain.Categories.Name.Set("Birds"))
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	token := ada.GetToken("/posts/new")
	values := func(category string) url.Values {
		return url.Values{"authenticity_token": {token}, "post[title]": {"Herons"}, "post[summary]": {""}, "post[body]": {"Two."}, "post[category_id]": {category}}
	}
	webtest.AssertText(t, ada.Post("/posts", values("99"), 422), "Choose a category from the list.")
	path := ada.Post("/posts", values(strconv.FormatInt(birds.ID, 10)), 303).Header().Get("Location")
	webtest.AssertControlValue(t, ada.Get(path+"/edit", 200), "post[category_id]", strconv.FormatInt(birds.ID, 10))
	short := ada.Submit(path+"/edit", path, url.Values{"post[summary]": {"Too short"}, "post[notify]": {"1"}}, 422)
	webtest.AssertText(t, short, "Use at least 20 characters, or leave it empty.")
	webtest.AssertChecked(t, short, "post[notify]", true)
	forged := values("99")
	forged.Set("_method", "patch")
	webtest.AssertText(t, ada.Post(path, forged, 422), "Choose a category from the list.")
}
`)
  sh("go test -count=1 ./web -run '^(TestPostForm|TestPostChoices)$'")

  // A form without a table, with its rejected and its accepted answer.
  mkdirSync(at("web/contact"))
  write("web/contact/contact_test.go",`package contact

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

${message}
type controller struct{ controllers.ApplicationController }

func (c controller) create(ctx context.Context, send func(context.Context, Message) error) (bool, error) {
	${send}	return sent, err
}

func TestContact(t *testing.T) {
	for text, want := range map[string]bool{"": false, "Hello": true} {
		r := httptest.NewRequest("POST", "/contact", strings.NewReader("message[email]=a@example.org&message[text]="+text))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		calls := 0
		var c controller
		c.Request, c.Paths = r, "/contact"
		sent, err := c.create(t.Context(), func(context.Context, Message) error { calls++; return nil })
		if err != nil || sent != want || calls == 1 != want {
			t.Fatal(text, sent, calls, err)
		}
	}
}
`)
  sh("gofmt -w web/contact && go test -count=1 ./web/contact")
  assert.ok(search.includes('method: "get"'))
}

export async function checkPages(app,{chapter,run,browser,withServer}) {
  const {sh,read,write,edit}=tools(app,run)
  const [index,data,list,helper,byline,useByline,box,useBox,title,setTitle,frame,form,generate,counter,counted]=chapter("pages",15)
  const controller="web/controllers/posts/posts_controller.go", base="web/controllers/application_controller.go"
  const view=name=>"web/views/posts/"+name+".html.grail"
  assert.ok(read(controller).includes(index.trim()) && read(controller).includes(data),"the blog's pages")

  write(view("index"),read(view("index")).replace(/<ul>[^]*<\/ul>\n/,()=>list))
  assert.ok(read(view("index")).includes(list))
  write(base,read(base)+"\n"+helper)
  edit(base,"import (\n",'import (\n"fmt"\n"strings"\n')
  const layout="web/views/layouts/application.html.grail"
  const generated=read(layout).match(/\t<title>.*<\/title>\n/)
  assert.ok(generated,"the layout's title")
  edit(layout,generated[0],title)
  write("web/views/posts/_byline.html.grail",byline)
  mkdirSync(join(app,"web/views/shared"))
  write("web/views/shared/_box.html.grail",box)
  const show=read(view("show"))
  assert.ok(show.startsWith(setTitle),"the post's page names itself")
  const page=setTitle+frame+useByline+useBox+show.slice(show.indexOf("<section>"))
  write(view("show"),page)
  write(view("edit"),form.replace("{{ f.Rows() }}",()=>counted))
  sh(generate)
  write("web/assets/controllers/counter_controller.js",counter)
  sh("gofmt -w web && bin/grail lint")

  await withServer("exec bin/grail server",async (address,nextBuild)=>{
    const context=await browser.newContext()
    const tab=await context.newPage()
    tab.setDefaultTimeout(10000)
    await tab.goto(address+"/session/new")
    await tab.getByLabel("Email address").fill("ada@example.org")
    await tab.getByLabel("Password").fill("a long password")
    await tab.getByRole("button",{name:"Sign in"}).click()
    await tab.getByLabel("Email address").waitFor({state:"detached"})
    await tab.goto(address+"/posts/new")
    await tab.getByLabel("Title").fill("<Herons>")
    await tab.getByLabel("Body").fill("Two")
    await tab.getByRole("button",{name:"Save post"}).click()
    await tab.getByText("1 min read, draft").waitFor()
    await tab.getByRole("heading",{name:"About this blog"}).waitFor()
    assert.equal(await tab.title(),"<Herons>")
    const path=new URL(tab.url()).pathname

    // Editing in place leaves the address and a half-written comment alone.
    const comment=tab.getByRole("textbox").last(), save=tab.getByRole("button",{name:"Save post"})
    await comment.fill("half a comment")
    await tab.getByText("Edit post").click()
    await tab.getByText("3 characters").waitFor()
    await tab.getByLabel("Body").first().fill("Two herons")
    await tab.getByText("10 characters").waitFor()
    await tab.getByLabel("Title").fill("")
    await save.click()
    await tab.getByText("Title is required.").waitFor()
    await tab.getByLabel("Title").fill("Egrets")
    await save.click()
    await tab.getByRole("heading",{name:"Egrets"}).waitFor()
    assert.equal(await comment.inputValue(),"half a comment")
    assert.equal(new URL(tab.url()).pathname,path)
    await tab.getByRole("button",{name:"Publish"}).click()
    await tab.getByRole("button",{name:"Publish"}).waitFor({state:"detached"})
    await tab.goto(address+"/posts")
    await tab.getByText(/Egrets\s[^]* ago/).waitFor()

    // A misspelled field stops the page until it's corrected, without a restart.
    write(view("show"),page.replace("data.Title }}</h2>","data.Titel }}</h2>"))
    const broken=await tab.goto(address+path)
    assert.equal(broken.status(),503)
    assert.equal(broken.headers()["cache-control"],"no-store")
    assert.match(await tab.locator("body").innerText(),/unknown field Titel/)
    write(view("show"),page)
    assert.equal((await tab.reload()).status(),200)

    // Only a request for this frame goes without the layout.
    const shown='var show = web.Page("posts/show", web.WithID((*PostsController).Show))'
    edit(controller,shown,shown+'.InFrame(func(PostPage) string { return "post" })')
    await nextBuild()
    for (const id of ["post","another"]) {
      const response=await context.request.get(address+path,{headers:{"Turbo-Frame":id}})
      assert.match(response.headers().vary,/\bTurbo-Frame\b/i)
      const html=await response.text()
      assert.ok(html.includes('<turbo-frame id="post"'))
      assert.equal(html.includes("<main>"),id==="another")
    }
    await tab.goto(address+path)
    await tab.getByRole("button",{name:"Delete post"}).click()
    await tab.waitForURL(address+"/posts")
    await context.close()
  },app,process.env,{detached:true})
}
