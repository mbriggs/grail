# Find your way around

Trace a product request and decide where to put the next change.

## Start with a URL {#url}

Find the products collection in `web/routes.go`. Its resource registration maps the list, detail, new and edit pages to the products controller. The same registration also accepts writes. To change the public address of the collection, start with the path constant here and check the request tests that use the old address.

## Keep a rule near the write {#domain}

A low-stock label belongs on the product page. A rule that prevents a negative count belongs in `ProductInput.Validate` in `domain/product.go`. If a second writer can bypass that method, enforce the invariant in SQL as well. A template can hide a button but cannot protect a write.

## Know which files to edit {#ownership}

Edit the scaffolded controller, domain logic, tests and templates directly. Keep your SQL migrations under `db/migrate`. Grail rewrites `domain/records.gen.go` from the database. To add a column, write a migration and regenerate the records. Commit both so a teammate can build without inspecting your database.

Use a new domain package when a team needs an independent vocabulary and write policy. Keep foreign keys in the database across that boundary. Expose a narrow read through the owning package or a database view when a second domain needs it.
