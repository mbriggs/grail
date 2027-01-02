// Runs the code of the subject guides in the finished blog.
import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync} from "node:fs"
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
  const {at,sh,write,read}=tools(app,run)
  const [build,visible,scope,list,page,preload,other,counts,pluck,each,batches,query,top,text]=chapter("find-records",14)
  write("domain/find.go",'package domain\n\nimport "github.com/mbriggs/grail/record"\n\n'+scope)
  write("domain/queries.sql",(existsSync(at("domain/queries.sql")) ? read("domain/queries.sql")+"\n" : "")+query)
  sh("bin/grail db:generate")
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
    list:'number := int64(1)\n'+list+check+want("len(posts.Rows) == 2 && !posts.More && posts.Previous() == 0","one page"),
    page:'search, number := "ER", int64(9)\n'+page.replace("return nil, err","t.Fatal(err)")+check+want("len(posts) == 2 && page.Number == 1 && page.Pages == 1","page"),
    preload:preload+check+want("len(posts) == 2 && posts[0].User == nil && posts[1].User != nil","author"),
    comments:all("p.Order(p.ID.Asc()).Preload(p.Comments)")+want("len(posts[0].Comments) == 2","comments"),
    other:other+check+want("len(posts) == 1","one post, though Cy wrote twice"),
    counts:counts+check+want('counts["drafts"] == 1 && counts["published"] == 1',"counts")+pluck+check+want('len(titles) == 3 && titles[0] == "Draft"',"titles"),
    each:"file := &strings.Builder{}\nvar err error\n"+each+check+want('file.String() == "a@example.org\\n"',"every subscriber"),
    batches:"var err error\n"+batches+check+all("p.Where(p.UserID.Eq(ada))")+want("len(posts) == 2","batches"),
    top:top+check+want('len(top) == 1 && top[0] == (domain.TopCommentersRow{Author: "Cy", Comments: 2, Posts: 1})',"commenters"),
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
