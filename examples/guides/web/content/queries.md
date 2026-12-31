# Read products

The packing team needs to identify a product from a label and see which items are closest to selling out. Try a lookup that can fail in two ways. Use one filter for both a packing list and a nightly export. Then put a search box on the catalog.

## Follow the index {#index}

In the [shop](/guides/shop), open the products controller and find the body of `Index`. The scaffold orders rows by ID so the first product stays first between requests. Each result is a [product you can edit](/guides/records#changes).

```go
return domain.Products.Order(domain.Products.ID.Asc()).All(ctx, c.DB)
```

Read the line from left to right. `domain.Products` gives you the generated table and its columns. `Order` returns a collection that describes which rows to read and in what order. Up to this point, Grail has sent nothing to the database. The application wraps its database pool once at startup and passes that `record.DB` to each controller as `c.DB`. `All` runs the query on that handle and returns a slice of products and an error.

## Match a label to one product {#one}

A label says **Jar**. There might be no jar in the catalog, or there might be two sizes with the same name. In either case the packer needs a product ID before choosing a box.

| What you know | What to call |
| --- | --- |
| You have the ID. | `Products.Find(ctx, db, id)` |
| Exactly one row should match the filter. | `jars.Sole(ctx, db)` |
| You want the first matching product in ID order. | `jars.First(ctx, db)` |
| Any matching product will do. | `jars.Take(ctx, db)` |

`First` and `Take` both respect an explicit order. Without one, `First` uses the generated table’s primary key. `Take` leaves the choice to the database.

If two columns identify a row, pass both to `Find`. See how the shop [counts the same product at two warehouses](/guides/composite-keys).

Save this as `domain/lookup_test.go` in either shop. For [PostgreSQL](#postgresql), check the test role before running it.

```go
package domain

import (
	"database/sql"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record"
)

func TestJarLabel(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	jars := Products.Where(Products.Name.Eq("Jar"))
	if _, err := jars.Sole(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty catalog: %v", err)
	}

	in := Product{Name: "Jar", InventoryCount: 1}
	small, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount))
	if err != nil {
		t.Fatal(err)
	}
	match, err := jars.Sole(ctx, db)
	if err != nil || match.ID != small.ID {
		t.Fatalf("one jar: %v, %v", match, err)
	}

	in.InventoryCount = 8
	if _, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount)); err != nil {
		t.Fatal(err)
	}
	if _, err := jars.Sole(ctx, db); !errors.Is(err, record.ErrTooManyRows) {
		t.Fatalf("ambiguous label: %v", err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestJarLabel$'
```

The test builds `jars` once. Each call to `Sole` reads the rows that match at that moment. Check the error before reading the product through the returned pointer.

In the last assertion, try `jars.Limit(1).Sole(ctx, db)`. The test fails with `ambiguous label: <nil>`. Grail checks the page you asked for, and that page holds only one jar. Remove the limit to check the whole set. If your shop forbids duplicate names, enforce that rule with a unique index.

## Find low stock {#low-stock}

For this shop, low stock means fewer than five units. A product with five units should stay off both lists. Here’s how the same four products should appear.

| Product in creation order | Units | Packing position | Export batch |
| --- | ---: | ---: | ---: |
| Mug | 3 | 2 | 1 |
| Tray | 5 | — | — |
| Cup | 1 | 1 | 1 |
| Bowl | 3 | 3 | 2 |

Save this as `domain/low.go` in the [SQLite shop](/guides/shop). The package name gives us direct access to `Products`. A `record.DB` argument lets the caller supply the pool or a transaction.

```go
package domain

import (
	"context"

	"github.com/mbriggs/grail/record"
)

func lowStock() record.Collection[Product] {
	return Products.Where(Products.InventoryCount.Lt(5))
}

func LowStock(ctx context.Context, db record.DB) ([]Product, error) {
	return lowStock().Order(Products.InventoryCount.Asc(), Products.ID.Asc()).All(ctx, db)
}

func WalkLowStock(ctx context.Context, db record.DB, size int, visit func([]Product) error) error {
	return lowStock().FindInBatches(ctx, db, record.BatchOptions[Product]{Size: size}, visit)
}
```

`Asc()` puts the lowest count first. The mug and bowl tie at three units. Ordering by ID after the count puts the mug first because you created it earlier. Without that second column, the database can return the tied products in either order.

To find the highest count below five, use `Products.InventoryCount.Desc()` and keep the ID order. The mug still wins the tie. The test below uses `First` to read just that product. You’ll find [Desc](https://pkg.go.dev/github.com/mbriggs/grail/arel#NumberField) on `arel.NumberField`, which supplies the ordering methods for the generated number column.

Collections are immutable. Calling `lowStock().Order(Products.ID.Asc())` and discarding the result loses the ordering. Run `bin/grail lint` to catch discarded collections.

## Walk a large result {#batches}

The export walks by primary key. That cursor stays put when the count changes. Each call to the visitor receives one batch. Returning an error stops the walk. The visitor can send the batch to another system without collecting the entire result in memory.

Rows can enter or leave the filter between queries. Decide whether you need a consistent snapshot before running an export alongside live updates. If so, run the walk in a read transaction and account for how long it will stay open. Keep slow network calls outside the transaction.

## Check order and membership {#test}

Save this as `domain/low_test.go`. The test uses the shop’s embedded migrations to build a temporary database. None of the products in your development shop take part.

```go
package domain

import (
	"slices"
	"testing"

	"example.com/shop/internal/testapp"
)

func TestLowStock(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	for _, in := range []Product{
		{Name: "Mug", InventoryCount: 3},
		{Name: "Tray", InventoryCount: 5},
		{Name: "Cup", InventoryCount: 1},
		{Name: "Bowl", InventoryCount: 3},
	} {
		if _, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount)); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := LowStock(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Name != "Cup" || rows[1].Name != "Mug" || rows[2].Name != "Bowl" {
		t.Fatalf("packing order %v", rows)
	}

	highest, err := lowStock().
		Order(Products.InventoryCount.Desc(), Products.ID.Asc()).
		First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if highest.Name != "Mug" {
		t.Fatalf("highest count below five: got %s, want Mug", highest.Name)
	}

	var batches []int
	var names []string
	err = WalkLowStock(ctx, db, 2, func(page []Product) error {
		batches = append(batches, len(page))
		for _, row := range page {
			names = append(names, row.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(batches, []int{2, 1}) || !slices.Equal(names, []string{"Mug", "Cup", "Bowl"}) {
		t.Fatalf("export %v in batches %v", names, batches)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestLowStock$'
```

The packing list starts with the cup. Try changing only `Products.ID.Asc()` in the test to `Products.ID.Desc()`. The bowl now wins the tie. Restore `Asc()`.

The first export batch contains the mug and cup, in that order. The second contains just the bowl.

Try changing the batch size from two to three in the call to `WalkLowStock`. The packing assertion still passes. The export now reports a single batch of three, with the names in the same order. Restore the batch size to two.

## Search and page the index {#search-box}

The catalog has outgrown one page. Give it a search box and tabs for low stock and sold out, and show 20 products at a time. In the products controller, import `net/url`, `strconv`, `strings`, `github.com/mbriggs/grail/arel` and `github.com/mbriggs/grail/record`, then replace `Index`.

```go
const (
	perPage = 20
	maxPage = 500
)

var stockFilters = map[string]arel.Predicate[*domain.Product]{
	"":     arel.True[*domain.Product](),
	"low":  domain.Products.InventoryCount.Between(1, 4),
	"gone": domain.Products.InventoryCount.Eq(0),
}

type stockTab struct {
	Stock, Label, Path string
	Count              int64
}

type productList struct {
	Products       []domain.Product
	Tabs           []stockTab
	Search, Stock  string
	Previous, Next string
}

func (c *ProductsController) Index(ctx context.Context) (productList, error) {
	list := productList{Search: strings.TrimSpace(c.Query.Get("q")), Stock: c.Query.Get("stock")}
	if _, ok := stockFilters[list.Stock]; !ok {
		list.Stock = ""
	}
	page, err := strconv.Atoi(c.Query.Get("page"))
	if err != nil || page < 1 || page > maxPage {
		page = 1
	}
	rows := domain.Products.Order(domain.Products.Name.Asc(), domain.Products.ID.Asc())
	if list.Search != "" {
		rows = rows.Where(domain.Products.Name.ContainsFold(list.Search))
	}
	link := func(stock string, page int) string {
		return string(c.Paths) + "?" + url.Values{"q": {list.Search}, "stock": {stock}, "page": {strconv.Itoa(page)}}.Encode()
	}
	counts, err := record.Counts(ctx, c.DB, rows, stockFilters)
	if err != nil {
		return productList{}, err
	}
	list.Tabs = []stockTab{{Label: "All"}, {Stock: "low", Label: "Low stock"}, {Stock: "gone", Label: "Sold out"}}
	for i := range list.Tabs {
		tab := &list.Tabs[i]
		tab.Path, tab.Count = link(tab.Stock, 1), counts[tab.Stock]
	}
	// One extra row says whether there is a next page.
	list.Products, err = rows.Where(stockFilters[list.Stock]).Offset((page-1)*perPage).Limit(perPage+1).All(ctx, c.DB)
	if err != nil {
		return productList{}, err
	}
	if len(list.Products) > perPage {
		list.Products = list.Products[:perPage]
		if page < maxPage {
			list.Next = link(list.Stock, page+1)
		}
	}
	if page > 1 {
		list.Previous = link(list.Stock, page-1)
	}
	return list, nil
}
```

`ContainsFold` finds the text anywhere in the name, whatever its case. It treats `%` and `_` as ordinary characters, so a search for **50%** finds that sale and leaves **500** alone. SQLite ignores case only for the letters A to Z. PostgreSQL follows the database’s locale.

`record.Counts` counts every tab in one query, over the products that match the search. Call it before you add the tab's own filter, or every tab would count only the products in that one. A limit is an error, because it would apply after counting. `arel.True` counts them all. The list is a second query, so a product sold in between can make a tab's number differ from its list. If a column can be empty, a product without a value fits neither `Lt(5)` nor `Lt(5).Not()`.

Every link carries the search and the tab, or **Next** would drop them. Ordering by ID after the name keeps two products with one name from trading places between pages.

Replace `web/views/products/index.html.grail`.

```grail
{% FormTag(view.Paths, method: "get") do |f| %}
	{{ f.SearchField("q", value: data.Search, aria: {label: "Search products"}) }}
	{{ f.HiddenField("stock", value: data.Stock) }}
	{{ f.Submit("Search") }}
{% end %}
<nav aria-label="Stock">
	{% for tab in data.Tabs %}{{ LinkTo(tab.Label, tab.Path, aria: {current: tab.Stock == data.Stock}) }} {{ tab.Count }}{% end %}
</nav>
{{ LinkTo("New product", view.Paths.New()) }}
<ul>
	{% for row in data.Products %}<li>{{ LinkTo(row.Name, view.Paths.Show(row.ID)) }}</li>
	{% else %}<li>No products found.</li>{% end %}
</ul>
{% if data.Previous != "" %}{{ LinkTo("Previous", data.Previous, rel: "prev") }}{% end %}
{% if data.Next != "" %}{{ LinkTo("Next", data.Next, rel: "next") }}{% end %}
```

Save this as `web/product_search_test.go`. It follows **Next** from a filtered page and checks the tabs.

```go
package web_test

import (
	"fmt"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestProductSearch(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	if resourceSession != nil {
		resourceSession(t, db, client)
	}
	add := func(name string) {
		t.Helper()
		if _, err := domain.Products.Create(t.Context(), db, domain.Products.Name.Set(name), domain.Products.InventoryCount.Set(1)); err != nil {
			t.Fatal(err)
		}
	}
	add("50% Off Mug")
	add("500 off")
	for i := range 21 {
		add(fmt.Sprintf("Plate %02d", i))
	}
	if _, err := domain.Products.Create(t.Context(), db, domain.Products.Name.Set("Plate rack"), domain.Products.InventoryCount.Set(0)); err != nil {
		t.Fatal(err)
	}

	sale := client.Get("/products?q=50%25+off", 200).Body.String()
	if !strings.Contains(sale, "50% Off Mug") || strings.Contains(sale, "500 off") {
		t.Fatal(sale)
	}
	first := client.Get("/products?q=plate&stock=low", 200).Body.String()
	if !strings.Contains(first, "Plate 19") || strings.Contains(first, "Plate 20") || strings.Contains(first, "Previous") {
		t.Fatal(first)
	}
	for _, tab := range []string{">All</a> 22", ">Low stock</a> 21", ">Sold out</a> 1", `aria-current="true"`} {
		if !strings.Contains(first, tab) {
			t.Fatalf("no %s in %s", tab, first)
		}
	}
	gone := client.Get("/products?q=plate&stock=gone", 200).Body.String()
	if !strings.Contains(gone, "Plate rack") || strings.Contains(gone, "Plate 00") {
		t.Fatal(gone)
	}
	_, next, _ := strings.Cut(first, `href="/products?page=2`)
	query, _, _ := strings.Cut(next, `"`)
	last := client.Get("/products?page=2"+strings.ReplaceAll(query, "&amp;", "&"), 200).Body.String()
	if !strings.Contains(last, "Plate 20") || strings.Contains(last, "Plate rack") || strings.Contains(last, "Mug") || strings.Contains(last, ">Next<") {
		t.Fatal(last)
	}
}
```

```bash
go test -count=1 -v ./web -run '^TestProductSearch$'
```

The database still reads and discards every skipped row, so a late page costs more than an early one. That is why the code stops at page 500. A name search also reads the whole table. For a large catalog, add a trigram index on PostgreSQL or a full-text table on SQLite.

## Keep a transaction together {#transaction}

Inside a transaction, pass the transaction handle to every query that must see the same writes. Using the pool in one helper can read an older value on another connection. With one available SQLite connection, it can also wait for the caller to release the connection it already holds.

## Try PostgreSQL {#postgresql}

Copy `domain/low.go`, `domain/low_test.go` and `domain/lookup_test.go` to the [PostgreSQL shop](/guides/records#postgresql) and run the same tests. To try the search page there, make the same controller and view changes and copy `web/product_search_test.go`. The generated `testapp.Records(t)` selects the database adapter. The filter, ordering and batch code stay the same.
