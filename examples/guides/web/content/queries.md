# Read products

Return a predictable list of products using the column types generated from your schema.

## Follow the index {#index}

Open the products controller and find the body of Index. The scaffold orders rows by ID so the first product stays first between requests.

```go
return domain.Products.Order(domain.Products.ID.Asc()).All(ctx, c.DB)
```

The relation describes the query. Calling `All` executes it using the supplied context and database. The returned slice belongs to the caller.

## Find low stock {#low-stock}

For a reusable report, put the query in the domain package. The expression inside that package can use the generated names directly.

```go
low := Products.Where(Products.InventoryCount.Lt(5))
return low.Order(Products.InventoryCount.Asc(), Products.ID.Asc()).All(ctx, db)
```

Order by ID last to settle ties. A relation is immutable. Calling `low.Order` without keeping its return value leaves the original order unchanged. Run `bin/grail lint` to catch discarded relations.

## Keep a transaction together {#transaction}

Inside a transaction, pass the transaction handle to every query that must see the same writes. Using the pool in one helper can read an older value on another connection. With one available SQLite connection, it can also wait for the caller to release the connection it already holds.
