import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration}=tools(app,run)
  const code=pick(chapter("forms",22))
  const input="domain/post/input.go", controller="web/controllers/posts/posts_controller.go"
  const views=["new","edit"].map(name=>"web/views/posts/"+name+".html.grail")
  const flat=text=>text.replace(/\s+/g," ")
  assert.ok(flat(read(input)).includes(flat(code("type Input struct").replace(/ \/\/.*/g,"")).trim().split(" UserID")[0]))
  for (const view of views) assert.ok(read(view).includes(code("{{ f.Rows() }}")),view)
  assert.ok(read(controller).includes(code("web.FormPages(").split("\n")[0]))

  // Choices, an extra question and rules, on the blog's posts
  sh("grail generate model Category name:string:uniq && grail generate migration AddCategoryToPosts category:references")
  edit(migration("create_categories"),'"name" TEXT,','"name" TEXT NOT NULL,')
  edit(migration("add_category_to_posts"),'"category_id" INTEGER NOT NULL','"category_id" INTEGER')
  sh("grail db:migrate")
  const body='\tBody   string `form:"body" label:"Body" control:"textarea"`\n'
  edit(input,body,body+'\tCategoryID *int64 `form:"category_id" label:"Category"`\n\tNotify bool\n')
  edit(input,"\trow.Body = in.Body\n","\trow.Body = in.Body\n\trow.CategoryID = in.CategoryID\n")
  edit(input,method(read(input),"Input","Validate"),code("errs.Check(p.Body"))
  edit(input,"import (\n",'import (\n"strings"\n')
  edit(controller,code("web.FormPages(").split("\n")[1]+"\n",code("web.FormPagesWith("))
  edit(controller,code("web.FormPages(").split("\n")[0]+"\n",code("func postFields("))
  edit(controller,method(read(controller),"PostsController","save"),code(") save(ctx"))
  const wiring=code("Create: (*PostsController).Create")
  write(controller,read(controller).replace(/^\t\t(New|Edit|Create|Update): .*\n/gm,"").replace("\t\tIndex:   index.Run,\n",()=>"\t\tIndex:   index.Run,\n"+wiring))
  edit(controller,"import (\n",'import (\n"net/http"\n')
  const page=code("{{ f.Row(\"body\", rows: 20) }}").replace("\t{{ f.Submit",'\t{{ f.Row("category_id") }}\n\t{{ f.Row("notify") }}\n\t{% f.Row("title", id: "again") do %}{{ f.TextField("title", id: "again", autocomplete: "off") }}{% end %}\n\t{{ f.Submit').replace(/\t\{% f\.Row\("title", id.*\n/,"")
  for (const view of views) edit(view,code("{{ f.Rows() }}"),page)
  const show="web/views/posts/show.html.grail"
  write(show,read(show)+code('ButtonTo("Publish"'))
  assert.ok(code("lock_version:integer").startsWith("grail generate scaffold Order"))

  // The shapes that the blog doesn't have
  write("web/controllers/samples/samples_controller.go",`package samples

import (
	"context"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

${code("type Message struct")}
${code("type priceRow struct")}
type SamplesController struct{ controllers.ApplicationController }

func (c *SamplesController) Contact(ctx context.Context, send func(context.Context, Message) error) (bool, error) {
	${code("messageFields(c.Form(0)")}	return sent, err
}

type Prices struct{ Rows []web.ChildRecord[priceRow, priceRow] }

var pricesPage = web.Page("samples/prices", (*SamplesController).Edit)

func (c *SamplesController) Edit(context.Context) (Prices, error) {
	rows, err := priceRows.Parse("prices", savedPrices(), nil, nil)
	return Prices{rows}, err
}

func (c *SamplesController) Update(context.Context) (web.Response, error) {
	saved, r := savedPrices(), c.Request
	${code("priceRows.Parse(")}	return web.RenderJSON(rows[0].Input, 200), nil
}

func savedPrices() []priceRow { return []priceRow{{ID: 4, Name: "Mug", Price: 5}} }

func Name(ctx context.Context, app controllers.ApplicationController, name string) (domain.Category, error) {
	row, err := domain.Categories.Create(ctx, app.DB, domain.Categories.Name.Set(name))
	${code("IsUniqueConflict(")}	return row, err
}

type list struct{ Search string }

func (list) Path() string { return "/samples/search?order=oldest&q=old&page=2" }

var searchPage = web.Page("samples/search", (*SamplesController).Search)

func (*SamplesController) Search(context.Context) (list, error) { return list{"herons"}, nil }

var fixed = ${code('Value: "draft"').trim()}

func Actions(app controllers.ApplicationController) web.Actions {
	c := SamplesController{app}
	c.Paths = "/samples"
	c.LoadViews(pricesPage, searchPage)
	_ = fixed
	return web.BindActions(c, web.Methods[*SamplesController]{Edit: pricesPage.Run, Update: (*SamplesController).Update, Member: web.Custom[*SamplesController]{"GET search": searchPage.Run}})
}
`)
  write("web/views/samples/prices.html.grail",code("FieldsFor(row)"))
  write("web/views/samples/search.html.grail",code("HiddenFields("))

  // A form below a list
  write("domain/categories.go",`package domain

import (
	"context"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

func AddCategory(ctx context.Context, db record.DB, name string) error {
	_, err := Categories.Create(ctx, db, Categories.Name.Set(name))
	if Categories.IsUniqueConflict(err, Categories.Name) {
		var errs model.Errors[Category]
		errs.Add(Categories.Name, "That name is taken.")
		return errs.Err()
	}
	return err
}
`)
  write("web/controllers/categories/categories_controller.go",`package categories

import (
	"context"
	"net/http"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

type categoryInput struct {
	Name string \`form:"name" label:"Name"\`
}

func (in categoryInput) Validate() model.Errors[domain.Category] {
	var errs model.Errors[domain.Category]
	errs.Require(domain.Categories.Name, in.Name, "Enter a name.")
	return errs
}

var categoryFields = web.RecordForm[domain.Category, categoryInput]("category")

${code("type CategoriesController struct")}
func Actions(app controllers.ApplicationController, collection string) web.Actions {
	c := CategoriesController{ApplicationController: app}
	c.Paths = web.Paths("/" + collection)
	c.LoadViews(categoriesPage)
	return web.BindActions(c, web.Methods[*CategoriesController]{Index: categoriesPage.Run, Create: (*CategoriesController).Create}, web.HTMLOnly)
}
`)
  write("web/views/categories/index.html.grail",`<h2>Categories</h2>
<ul>{% for row in data.Rows %}<li>{{ row.Name }}</li>{% end %}</ul>
{% FormWith(data.Form) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Add category") }}
{% end %}
`)
  edit("web/resources.go","\t// grail:resources\n",'\tweb.NewRoutes(mux).Resources("categories", "id", categories.Actions(app, "categories"))\n\t// grail:resources\n')
  edit("web/resources.go",'\t"example.com/blog/web/controllers/posts"\n','\t"example.com/blog/web/controllers/categories"\n\t"example.com/blog/web/controllers/posts"\n')
  edit("web/resources.go","\t// grail:resources\n",'\tweb.NewRoutes(mux).Resource("samples", samples.Actions(app))\n\t// grail:resources\n')
  edit("web/resources.go",'\t"example.com/blog/web/controllers/posts"\n','\t"example.com/blog/web/controllers/posts"\n\t"example.com/blog/web/controllers/samples"\n')
  write("web/controllers/samples/samples_controller_test.go",`package samples

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContact(t *testing.T) {
	for text, want := range map[string]bool{"": false, "Hello": true} {
		r := httptest.NewRequest("POST", "/contact", strings.NewReader("message[email]=a@example.org&message[text]="+text))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		calls := 0
		var c SamplesController
		c.Request, c.Paths = r, "/contact"
		sent, err := c.Contact(t.Context(), func(context.Context, Message) error { calls++; return nil })
		if err != nil || sent != want || calls == 1 != want {
			t.Fatal(text, sent, calls, err)
		}
	}
}
`)
  const test=code("ada.SubmitFrom(").trim().split("\n").join("\n\t")
  write("web/form_guide_test.go",`package web_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"example.com/blog/web/controllers"
	"example.com/blog/web/controllers/samples"
	"github.com/mbriggs/grail/web/webtest"
)

func TestFormGuide(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	birds, err := domain.Categories.Create(t.Context(), db, domain.Categories.Name.Set("Birds"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := samples.Name(t.Context(), controllers.ApplicationController{DB: db}, "Birds"); err == nil || !strings.Contains(err.Error(), "That name is taken.") {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	${test}

	id := strconv.FormatInt(birds.ID, 10)
	page = ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {"Egrets"}, "post[body]": {"TODO"}, "post[category_id]": {id}, "post[notify]": {"1"}}, 422)
	webtest.AssertText(t, page, "Finish the text first.")
	webtest.AssertControlValue(t, page, "post[category_id]", id)
	webtest.AssertChecked(t, page, "post[notify]", true)
	path := ada.SubmitFrom(page, "/posts", url.Values{"post[body]": {"Done."}}, 303).Header().Get("Location")
	ada.AssertRoutes(ada.Get(path, 200))

	list := ada.Get("/categories", 200)
	if _, err := domain.Categories.Create(t.Context(), db, domain.Categories.Name.Set("Fish")); err != nil {
		t.Fatal(err)
	}
	for sent, message := range map[string]string{"": "Enter a name.", "Birds": "That name is taken."} {
		page = ada.SubmitFrom(list, "/categories", url.Values{"category[name]": {sent}}, 422)
		webtest.AssertText(t, page, message)
		webtest.AssertText(t, page, "Fish")
		webtest.AssertControlValue(t, page, "category[name]", sent)
	}
	ada.SubmitFrom(page, "/categories", url.Values{"category[name]": {"Frogs"}}, 303)
	page = ada.Get("/categories", 200)
	webtest.AssertText(t, page, "Frogs")
	webtest.AssertControlValue(t, page, "category[name]", "")

	styled := ada.Get("/posts/new", 200).Body.String()
	if strings.Count(styled, `+"`<div class=\"control\">`"+`) < 2 || !strings.Contains(styled, `+"`class=\"input\"`"+`) || !strings.Contains(styled, `+"`<div class=\"field\">`"+`) {
		t.Fatal(styled)
	}
	page = ada.Get("/samples/edit", 200)
	webtest.AssertText(t, page, "Mug")
	name := "prices[0][price]"
	webtest.AssertControlValue(t, page, name, "5")
	webtest.AssertControlValue(t, ada.SubmitFrom(page, "/samples", url.Values{name: {"soon"}}, 422), name, "soon")
	if body := ada.SubmitFrom(page, "/samples", url.Values{name: {"7"}}, 200).Body.String(); !strings.Contains(body, "7") || !strings.Contains(body, "Mug") {
		t.Fatal(body)
	}
	ada.SubmitFrom(page, "/samples", url.Values{"prices[0][id]": {"5"}}, 409)
	_, search, _ := strings.Cut(ada.Get("/samples/search", 200).Body.String(), "<main>")
	if !strings.Contains(search, "oldest") || strings.Contains(search, "old&") || strings.Contains(search, "authenticity_token") {
		t.Fatal(search)
	}
}
`)
  const base="web/controllers/application_controller.go"
  edit(base,method(read(base),"ApplicationController","Helpers"),code("WithRenderer(controls)"))
  edit(base,"import (\n",'import (\n"html/template"\n')
  sh("gofmt -w web domain && go vet ./... && grail lint && go test -count=1 ./web ./web/controllers/samples -run '^(TestFormGuide|TestContact)$'")
}
