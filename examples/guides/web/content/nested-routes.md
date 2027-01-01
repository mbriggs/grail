# Nest a review under a product

Build a small HTTP API that serves a review as JSON or plain text. The seller must sign in, and a review of a mug must never appear at a plate’s URL.

This chapter writes the lookup by hand to show how the scoping works. For ordinary pages, `bin/grail generate scaffold` takes `--under product` and writes the scoped controller for you. [Ask a question on the product page](/guides/questions) starts there.

## Constrain the lookup {#owner}

Use the SQLite shop after [adding reviews](/guides/reviews) and [installing authentication](/guides/authentication). Stop the development server. In this shop every seller can see every product. In a shop with separate catalogs, scope the products to the seller as well.

Create `domain/review.go`. The database can answer the question in a single query. The product ID is part of the lookup even though the review ID is unique.

```go
package domain

import (
	"context"

	"github.com/mbriggs/grail/record"
)

func ProductReview(ctx context.Context, db record.DB, product, review int64) (Review, error) {
	r := Reviews
	row, err := r.Where(r.ProductID.Eq(product), r.ID.Eq(review)).First(ctx, db)
	if err != nil {
		return Review{}, err
	}
	return *row, nil
}
```

## Offer two formats {#controller}

Create `web/controllers/reviews_controller.go`. Keep the sign-in filter from the application controller. The product controller's HTML-only wrapper would exclude both formats, so leave it off here.

```go
package controllers

import (
	"context"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/web"
)

type ReviewsController struct {
	ApplicationController
}

func Reviews(app ApplicationController) web.Actions {
	c := ReviewsController{ApplicationController: app}
	return web.BindActions(c, web.Methods[*ReviewsController]{
		Show: web.WithID((*ReviewsController).Show),
	})
}

func (c *ReviewsController) Show(ctx context.Context, product int64) (web.Response, error) {
	id, err := web.PathID(c.Request, "review")
	if err != nil {
		return nil, err
	}
	format := c.Negotiate(web.JSON, "text/plain")
	if format == "" {
		return web.RenderText("Choose JSON or plain text.", 406), nil
	}
	review, err := domain.ProductReview(ctx, c.DB, product, id)
	if err != nil {
		return nil, err
	}
	body := ""
	if review.Body != nil {
		body = *review.Body
	}
	if format == web.JSON {
		return web.RenderJSON(map[string]string{"comment": body}, 200), nil
	}
	return web.RenderText(body, 200), nil
}
```

`Negotiate` reads the request's Accept header and adds `Vary: Accept` to the response. With no preference, the first offer wins. The JSON response exposes only the comment. A new private column on the review will stay private.

## Attach the resource {#route}

In `web/resources.go`, replace the existing product registration with these two lines. Keep the `pathProducts` declaration and the generator marker in place.

```go
productRoutes := web.NewRoutes(mux).Resources(pathProducts, "id", products.Actions(app, pathProducts))
productRoutes.Resources("reviews", "review", controllers.Reviews(app))
```

A GET for `/products/7/reviews/42` gives `web.WithID` the product ID 7 and `web.PathID` the review ID 42. Only Show is registered. The parent path groups the URLs. The embedded application controller supplies authentication. The query checks ownership.

## Test a mismatched pair {#test}

Create `web/reviews_test.go`. Use the shop’s [test database](/guides/product-testing#isolation) and the sign-in helper from the generated session tests. The request with a mismatched product also sends the correct ID in the query string. It should still get a 404.

```go
package web_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestReadReview(t *testing.T) {
	ctx := t.Context()
	db := requestDB(t)
	mug, err := domain.Products.Create(ctx, db, domain.Products.Name.Set("Mug"), domain.Products.InventoryCount.Set(2))
	if err != nil {
		t.Fatal(err)
	}
	plate, err := domain.Products.Create(ctx, db, domain.Products.Name.Set("Plate"), domain.Products.InventoryCount.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	r := domain.Reviews
	row, err := r.Create(ctx, db, r.ProductID.Set(mug.ID), r.Body.Set("Great handle"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	path := fmt.Sprintf("/products/%d/reviews/%d", mug.ID, row.ID)
	client.Get(path, 302)
	signInForTest(t, db, client)
	client.Get(fmt.Sprintf("/products/%d/reviews/%d?id=%d", plate.ID, row.ID, mug.ID), 404)
	for accept, want := range map[string]string{
		"application/json": `{"comment":"Great handle"}`,
		"text/plain":       "Great handle",
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		req.Header.Set("Accept", accept)
		res := client.Do(req, 200)
		body := res.Body.String()
		if accept == "application/json" {
			body = strings.TrimSuffix(body, "\n")
		}
		if body != want || res.Header().Get("Vary") != "Accept" {
			t.Fatal(accept, res.Body.String(), res.Header())
		}
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Accept", "image/png")
	client.Do(req, 406)
}
```

```bash
go test -count=1 -v ./web -run '^TestReadReview$'
bin/grail lint
```

Try changing the permitted formats. Keep the request assertions alongside the route so a change to a filter or response type is visible to the next developer.
