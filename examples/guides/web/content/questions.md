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

## Describe the page once {#page}

Two actions show this page. The products controller shows it with an empty form. The questions controller shows it again after a mistake, with the customer’s words still in the form. Give both the same data.

Create `web/controllers/questions/product_page.go`.

```go
package questions

import (
	"context"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

// ProductPage is the data for web/views/products/show.html.grail.
type ProductPage struct {
	domain.Product
	Questions []domain.Question
	Form      web.Form[domain.Question]
}

const productPage web.View[*QuestionsController, ProductPage] = "products/show"

func NewProductPage(ctx context.Context, db record.DB, product domain.Product) (ProductPage, error) {
	target := web.Paths("/products").Nested(product.ID, "questions").Form(0)
	form, _ := questionFields(target, domain.Question{}, nil)
	return loadProductPage(ctx, db, product, form)
}

func loadProductPage(ctx context.Context, db record.DB, product domain.Product, form web.Form[domain.Question]) (ProductPage, error) {
	q := domain.Questions
	rows, err := q.Where(q.ProductID.Eq(product.ID)).Order(q.ID.Asc()).All(ctx, db)
	return ProductPage{product, rows, form}, err
}
```

In `web/controllers/products/products_controller.go`, import `example.com/shop/web/controllers/questions` and replace `Show`.

```go
func (c *ProductsController) Show(ctx context.Context, id int64) (questions.ProductPage, error) {
	product, err := c.find(ctx, id)
	if err != nil {
		return questions.ProductPage{}, err
	}
	return questions.NewProductPage(ctx, c.DB, product)
}
```

If you gave this page [a frame](/guides/templates#frames), `InFrame` now receives a `questions.ProductPage`. Change the type in its function, and put the markup below inside that frame.

## Return to the product {#save}

The scaffold sends a rejected question to its New page. In `web/controllers/questions/questions_controller.go`, add the product page to the views the controller loads.

```go
c.LoadViews(index, show, questionForms.New, questionForms.Edit, productPage)
```

The rejected page needs the same layout as the ordinary one. Grail finds the application layout, as it does for `web.Page`. If you made [a layout for products](/guides/templates#layouts), name it here with `productPage.WithLayout("products")`, because this controller is not `ProductsController`. For a fragment that should render alone, add `.WithoutLayout()` here.

Then replace `Create`.

```go
func (c *QuestionsController) Create(ctx context.Context) (web.Response, error) {
	f, in := questionFields(c.Form(0), domain.Question{}, c.Request)
	in.ProductID = c.product.ID
	saved, err := f.Save(in.Validate(), func() error {
		_, err := in.Save(ctx, c.DB, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !saved {
		return c.showProduct(ctx, f)
	}
	return c.backToProduct(), nil
}
```

Leave `save` where it is. Edit still uses it. Below it, replace `Destroy` with these three methods.

```go
func (c *QuestionsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	_, err := domain.Questions.DestroyWhere(ctx, c.DB, c.scope(), id)
	return questionForms.AfterWrite(c.backToProduct(), err)
}

// showProduct displays the page again with a rejected form.
func (c *QuestionsController) showProduct(ctx context.Context, form web.Form[domain.Question]) (web.Response, error) {
	page, err := loadProductPage(ctx, c.DB, c.product, form)
	if err != nil {
		return nil, err
	}
	c.Paths, c.Heading = "/products", "Products"
	return web.Render(c, productPage, page, 422), nil
}

func (c *QuestionsController) backToProduct() web.Response {
	return c.Redirect(web.Paths("/products").Show(c.product.ID))
}
```

[Form.Save](https://pkg.go.dev/github.com/mbriggs/grail/web#Form.Save) runs the write only if the form has no mistakes. It returns false without an error when the customer has something to fix. A database failure comes back as an error instead. `DestroyWhere` checks the product inside the delete itself, so a plate’s URL can’t delete a question about the mug.

The template builds its product links from `view.Paths`, so `showProduct` points that at the products before rendering.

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
	{% render "shared/fields", data.Form %}
	{{ f.Submit("Ask") }}
{% end %}
```

Run `bin/grail server` and open a product. Enter a name, leave the question empty and choose **Ask**. The product page returns with **Body is required.** and the name still filled in. Add the question and ask again. It joins the list.

Anyone can delete a question until you [install authentication](/guides/authentication). The generated pages for a single question still work. Link to Edit if you want customers to fix a typo.

## Test the mistakes {#test}

The generated `TestQuestions` follows the redirect to find the new question. That redirect now leads to the product. In `web/questions_test.go`, replace the line that starts with `path := post(base` with these two.

```go
post(base, values, 303)
path := base + "/" + strconv.FormatInt(exampleQuestion(t, db, client), 10)
```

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
		res := client.Post(page+"/questions", values, status)
		if status == 422 {
			webtest.AssertText(t, res, "Body is required.")
			webtest.AssertControlValue(t, res, "question[author]", "Ann")
			webtest.AssertText(t, res, "Mug")
			webtest.AssertText(t, res, "Products") // from the layout
		}
		return res.Header().Get("Location")
	}
	ask("", 422)
	if next := ask("Dishwasher safe?", 303); next != page {
		t.Fatal("went to", next)
	}
	webtest.AssertText(t, client.Get(page, 200), "Dishwasher safe?")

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

Add this method to the questions controller. The message commits with the question, or neither does.

```go
func (c *QuestionsController) change(ctx context.Context, write func(tx record.Tx) error) error {
	return c.DB.Transaction(ctx, func(tx record.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return c.Streams.Questions.For(c.product.ID).Reload(ctx, tx, "questions")
	})
}
```

In `Create`, use it for the write.

```go
saved, err := f.Save(in.Validate(), func() error {
	return c.change(ctx, func(tx record.Tx) error {
		_, err := in.Save(ctx, tx, 0)
		return err
	})
})
```

Do the same in `Destroy`. If you link to Edit, wrap the write in `save` too.

```go
err := c.change(ctx, func(tx record.Tx) error {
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

The frame marks the part to fetch again. `refresh_path` says where from. After a mistake the browser is at the questions URL, and the page there has no such frame. The form stays outside it, so a new question can’t replace what someone is typing. `data-turbo="false"` keeps **Delete** an ordinary button that returns to the whole page.

Start `bin/grail server` again. Open the mug in two windows and ask a question in one. It appears in the other. Each open page fetches its list again after a change, which costs one page request. If a page has a large audience, [send the rendered row](https://github.com/mbriggs/grail/blob/main/turbo/README.md) instead.
