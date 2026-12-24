# Ask a question on the product page

A customer wants to know whether the mug is dishwasher safe. Put the form and the earlier questions on the mug’s own page, and keep what the customer typed when something is missing.

## Generate the questions {#generate}

Start in the SQLite [shop](/guides/shop) with the server stopped. On PostgreSQL, [prepare the test database](/guides/migrations#postgresql) after each migration too. A question only makes sense beside its product, so generate it under one.

```bash
bin/grail generate scaffold Question author:string body:text --under product
```

The new pages live at `/products/{product_id}/questions`. The generated controller loads the product before every action, and its `scope` method holds only that product’s questions. You’ll keep both.

The foreign key stops you deleting a product that has questions. In this shop the questions go with it. In the new migration, replace `REFERENCES "products" (id)` with this clause and keep the comma after it.

```sql
REFERENCES "products" (id) ON DELETE CASCADE
```

```bash
bin/grail db:migrate
```

## Give the page its data {#page}

The product page now shows three things. Create `web/controllers/products/product_page.go` to describe them.

```go
package products

import (
	"example.com/shop/domain"
	"github.com/mbriggs/grail/web"
)

// ProductPage is the data for web/views/products/show.html.grail.
type ProductPage struct {
	domain.Product
	Questions []domain.Question
	Form      web.Form[domain.Question]
}
```

The form is part of the product page, so the products controller handles it. A mistake then brings back the same page, with the heading, links and layout it already had.

In `web/controllers/products/products_controller.go`, import `example.com/shop/domain/question`. Two actions will show the page, so move the `show` declaration out of `Actions`. Delete that line there and put these below `productForms`.

```go
var questionFields = web.RecordForm[domain.Question, question.Input]("question")
var show = web.Page("products/show", web.WithID((*ProductsController).Show))
```

If you gave this page [a frame](/guides/templates#frames) or [a layout](/guides/templates#layouts), move that along with it. `InFrame` now receives a `ProductPage`. Change the type in its function, and put the markup below inside that frame.

## Take the question {#save}

Replace `Show` with these three methods.

```go
func (c *ProductsController) Show(ctx context.Context, id int64) (ProductPage, error) {
	product, err := c.find(ctx, id)
	if err != nil {
		return ProductPage{}, err
	}
	form, _ := questionFields(c.Paths.Nested(id, "ask").Form(0), domain.Question{}, nil)
	return c.page(ctx, product, form)
}

func (c *ProductsController) page(ctx context.Context, product domain.Product, form web.Form[domain.Question]) (ProductPage, error) {
	q := domain.Questions
	rows, err := q.Where(q.ProductID.Eq(product.ID)).Order(q.ID.Asc()).All(ctx, c.DB)
	return ProductPage{product, rows, form}, err
}

func (c *ProductsController) Ask(ctx context.Context, id int64) (web.Response, error) {
	product, err := c.find(ctx, id)
	if err != nil {
		return nil, err
	}
	f, in := questionFields(c.Paths.Nested(id, "ask").Form(0), domain.Question{}, c.Request)
	in.ProductID = id
	saved, err := f.Save(in.Validate(), func() error {
		_, err := in.Save(ctx, c.DB, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	if saved {
		return c.RedirectWithNotice(c.Paths.Show(id), "Question posted."), nil
	}
	page, err := c.page(ctx, product, f)
	if err != nil {
		return nil, err
	}
	return show.Render(c, page, 422), nil
}
```

[Form.Save](https://pkg.go.dev/github.com/mbriggs/grail/web#Form.Save) runs the write only if the form has no mistakes. It returns false without an error when the customer has something to fix. A database failure comes back as an error instead.

Name the new action at the top of the `web.Methods` list.

```go
Custom: web.Custom[*ProductsController]{"Ask": web.WithID((*ProductsController).Ask)},
```

In `web/resources.go`, replace the line that registers the products. The nested questions keep theirs.

```go
shopProducts := products.Actions(app, pathProducts)
web.NewRoutes(mux).Resources(pathProducts, "id", shopProducts).Member("POST", "ask", shopProducts.Custom("Ask"))
```

Deleting a question should lead back to the product too. In `web/controllers/questions/questions_controller.go`, replace `Destroy`.

```go
func (c *QuestionsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	_, err := domain.Questions.DestroyWhere(ctx, c.DB, c.scope(), id)
	return questionForms.AfterWrite(c.RedirectWithNotice(web.Paths("/products").Show(c.product.ID), "Question deleted."), err)
}
```

`DestroyWhere` checks the product inside the delete itself, so a plate’s URL can’t delete a question about the mug.

At the end of `web/views/products/show.html.grail`, add the list and the form.

```grail
<h2>Questions</h2>
<ul>
	{% for question in data.Questions %}
		<li>
			<strong>{{ question.Author }}</strong> {{ question.Body }}
			{{ ButtonTo("Delete", view.Paths.Nested(data.ID, "questions").Show(question.ID), method: "delete") }}
		</li>
	{% else %}
		<li>No questions yet.</li>
	{% end %}
</ul>
{% FormWith(data.Form) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Ask") }}
{% end %}
```

Run `bin/grail server` and open a product. Enter a name, leave the question empty and choose **Ask**. The product page returns with **Body is required.** and the name still filled in. Add the question and ask again. It joins the list under **Question posted.**

Anyone can delete a question until you [install authentication](/guides/authentication). The generated pages at `/products/{product_id}/questions` still work, including New. If you add a rule about who may ask, apply it to both controllers. Link to Edit if you want customers to fix a typo.

## Test the mistakes {#test}

Create `web/product_questions_test.go`. The rejected page must keep the author’s name and the site layout. The plate’s URL tries to delete the mug’s question and gets a 404.

```go
package web_test

import (
	"net/url"
	"strconv"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestProductQuestions(t *testing.T) {
	ctx := t.Context()
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	if resourceSession != nil {
		resourceSession(t, db, client)
	}
	p := domain.Products
	mug, err := p.Create(ctx, db, p.Name.Set("Mug"), p.InventoryCount.Set(5))
	if err != nil {
		t.Fatal(err)
	}
	plate, err := p.Create(ctx, db, p.Name.Set("Plate"), p.InventoryCount.Set(5))
	if err != nil {
		t.Fatal(err)
	}
	page := "/products/" + strconv.FormatInt(mug.ID, 10)
	token := webtest.Token(t, client.Get(page, 200))
	ask := func(body string, status int) string {
		t.Helper()
		values := url.Values{"question[author]": {"Ann"}, "question[body]": {body}}
		values.Set("authenticity_token", token)
		res := client.Post(page+"/ask", values, status)
		if status == 422 {
			webtest.AssertText(t, res, "Body is required.")
			webtest.AssertControlValue(t, res, "question[author]", "Ann")
			webtest.AssertText(t, res, "Mug")
			webtest.AssertText(t, res, "Products") // from the layout
			webtest.AssertText(t, res, "Edit Product")
		}
		return res.Header().Get("Location")
	}
	ask("", 422)
	if next := ask("Dishwasher safe?", 303); next != page {
		t.Fatal("went to", next)
	}
	shown := client.Get(page, 200)
	webtest.AssertText(t, shown, "Question posted.")
	webtest.AssertText(t, shown, "Dishwasher safe?")

	row, err := domain.Questions.First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	remove := url.Values{"authenticity_token": {token}, "_method": {"DELETE"}}
	question := "/questions/" + strconv.FormatInt(row.ID, 10)
	client.Post("/products/"+strconv.FormatInt(plate.ID, 10)+question, remove, 404)
	client.Post(page+question, remove, 303)
	if left, err := domain.Questions.Exists(ctx, db); err != nil || left {
		t.Fatal(left, err)
	}
}
```

```bash
go test -count=1 -v ./web
bin/grail lint
```

## Show new questions as they arrive {#live}

This step is optional. A seller keeps the mug’s page open all morning. Stop the server and install live updates.

```bash
bin/grail generate live
bin/grail db:prepare
```

In `web/streams/streams.go`, add a stream to the `Streams` struct.

```go
Questions turbo.Stream[int64]
```

At the end of `New`, replace `return s, nil` with its declaration. The product’s ID picks who hears about a change. A public stream reaches anyone who has opened the page, even after they sign out. If only some people may see a product, [install authentication](/guides/authentication) and use `live.Private`, which checks each reader before every delivery.

```go
s.Questions, err = live.Public[int64]("questions")
return s, err
```

Both controllers write questions, so give them one method. Import `context` in `web/controllers/application_controller.go` and add it at the end. The message commits with the question, or neither does.

```go
// ChangeQuestions runs a write and tells the product's open pages about it.
func (c *ApplicationController) ChangeQuestions(ctx context.Context, product int64, write func(tx record.Tx) error) error {
	return c.DB.Transaction(ctx, func(tx record.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return c.Streams.Questions.For(product).Reload(ctx, tx, "questions")
	})
}
```

In `Ask`, use it for the write. Import `github.com/mbriggs/grail/record` in both controllers.

```go
saved, err := f.Save(in.Validate(), func() error {
	return c.ChangeQuestions(ctx, id, func(tx record.Tx) error {
		_, err := in.Save(ctx, tx, 0)
		return err
	})
})
```

The questions controller has its own pages, and they need to send the message too. In its `save`, replace the line that calls `in.Save`.

```go
var row domain.Question
err := c.ChangeQuestions(ctx, c.product.ID, func(tx record.Tx) (err error) {
	row, err = in.Save(ctx, tx, id)
	return err
})
```

In its `Destroy`, replace the line that deletes the question.

```go
err := c.ChangeQuestions(ctx, c.product.ID, func(tx record.Tx) error {
	_, err := domain.Questions.DestroyWhere(ctx, tx, c.scope(), id)
	return err
})
```

In the product template, replace `<ul>` with these lines.

```grail
{{ TurboStreamFrom(view.Streams.Questions.For(data.ID), refresh: "questions", refresh_path: view.Paths.Show(data.ID)) }}
{% TurboFrameTag("questions", refresh: "morph") do %}
<ul data-turbo="false">
```

Replace `</ul>` with these.

```grail
</ul>
{% end %}
```

The frame marks the part to fetch again. `refresh_path` says where from. After a mistake the browser is at the form’s URL, which has no page to fetch. The form stays outside it, so a new question can’t replace what someone is typing. `data-turbo="false"` keeps **Delete** an ordinary button that returns to the whole page.

Start `bin/grail server` again. Open the mug in two windows and ask a question in one. It appears in the other. Each open page fetches its list again after a change, which costs one page request. If a page has a large audience, [send the rendered row](https://github.com/mbriggs/grail/blob/main/turbo/README.md) instead.
