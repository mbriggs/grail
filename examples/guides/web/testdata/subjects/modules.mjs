import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,fails}=tools(app,run)
  const code=pick(chapter("modules",9))

  sh(code("--in billing"))
  assert.equal(read("grail.json"),code('"tables": ["invoices"]'))
  assert.ok(read("billing/invoice/input.go").includes("billing.Invoices.Save("))

  write("billing/bill.go",`package billing

import (
	"context"
	"errors"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/record"
)

var ErrAmount = errors.New("the amount must be above zero")

${code("func Bill(")}
${code("func Customers(")}`)
  write("domain/publish.go",`package domain

import (
	"context"

	"github.com/mbriggs/grail/record"
)

func Publish(ctx context.Context, db record.DB, postID int64) error {
	_, err := Posts.Update(ctx, db, postID, Posts.Title.Set("Published"))
	return err
}
`)
  write("sponsors/publish.go",`package sponsors

import (
	"context"

	"example.com/blog/billing"
	"example.com/blog/domain"
	"github.com/mbriggs/grail/record"
)

${code("func Publish(")}`)
  write("reports/queries.sql",code("BilledByUser :many"))
  edit("grail.json",'["invoices"]}\n','["invoices"]},\n    '+code('"package": "reports"').trim()+",\n    "+code('"package": "reminders"').trim()+"\n")
  write("billing/reminders/queries.sql",code("RaiseInvoices :exec"))
  sh("grail db:generate")
  write("sponsors/publish_test.go",`package sponsors_test

import (
	"errors"
	"testing"
	"time"

	"example.com/blog/billing"
	"example.com/blog/billing/reminders"
	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"example.com/blog/reports"
	"example.com/blog/sponsors"
)

func TestPublish(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	user, err := domain.CreateUser(ctx, db, "ada@example.org", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	post, err := domain.Posts.Create(ctx, db, domain.Posts.Title.Set("Draft"), domain.Posts.Body.Set("Text"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sponsors.Publish(ctx, db, post.ID, user.ID, 0); !errors.Is(err, billing.ErrAmount) {
		t.Fatal(err)
	}
	if found, err := domain.Posts.Find(ctx, db, post.ID); err != nil || found.Title != "Draft" {
		t.Fatal("kept half of a refused change", found.Title, err)
	}
	invoice, err := sponsors.Publish(ctx, db, post.ID, user.ID, 500)
	if err != nil {
		t.Fatal(err)
	}
	customers, err := billing.Customers(ctx, db, []billing.Invoice{invoice})
	if err != nil || customers[invoice.UserID].EmailAddress != user.EmailAddress {
		t.Fatal(customers, err)
	}
	rows, err := reports.BilledByUser(ctx, db)
	if err != nil || len(rows) != 1 || rows[0].Cents != 500 {
		t.Fatal(rows, err)
	}
	// An hour on either side of 30 days.
	for hours, want := range map[int]int64{30*24 - 1: 500, 30*24 + 1: 525} {
		rows := billing.Invoices
		created := time.Now().Add(-time.Duration(hours) * time.Hour)
		if _, err := rows.Update(ctx, db, invoice.ID, rows.Cents.Set(500), rows.CreatedAt.Set(created)); err != nil {
			t.Fatal(err)
		}
		if err := reminders.RaiseInvoices(ctx, db, time.Now().AddDate(0, 0, -30), 25); err != nil {
			t.Fatal(err)
		}
		if found, err := rows.Find(ctx, db, invoice.ID); err != nil || found.Cents != want {
			t.Fatal(hours, found.Cents, err)
		}
	}
}
`)
  sh("grail lint && go vet ./... && go test -count=1 -v ./sponsors -run '^TestPublish$'")

  // Move a table without touching the database.
  sh("grail generate scaffold Receipt number:string post:references && grail db:migrate")
  const migrations=run(app,"ls db/migrate")
  edit("grail.json",'["invoices"]','["invoices", "receipts"]')
  sh("mv domain/receipt billing/receipt && grail db:generate")
  fails("go vet ./...","domain/receipt")
  for (const file of ["web/receipts_test.go","web/controllers/receipts/receipts_controller.go","billing/receipt/input.go"]) {
    write(file,read(file).replaceAll("blog/domain/receipt","blog/billing/receipt").replaceAll("domain.Receipt","billing.Receipt")
      .replace(/^(.*)"example\.com\/blog\/domain"$/m,'$&\n\t"example.com/blog/billing"'))
  }
  sh("gofmt -w web billing")
  assert.equal(run(app,"ls db/migrate"),migrations)
  for (const file of ["web/receipts_test.go","web/controllers/receipts/receipts_controller.go","billing/receipt/input.go"]) {
    if (!/\bdomain\./.test(read(file))) write(file,read(file).replace(/^.*"example\.com\/blog\/domain"\n/m,""))
  }
  // The relation to the post stayed behind, and the page used it.
  edit("web/controllers/receipts/receipts_controller.go",".Preload(billing.Receipts.Post)","")
  sh("grail lint")
  fails("go test ./web -run Receipt","Post")
  edit("web/views/receipts/show.html.grail","data.Post.Title","data.PostID")
  sh("grail lint && go test -count=1 ./web -run 'Receipt'")

  // A list for domain too, so that a new table needs a module.
  sh("grail generate controller admin/Invoices --from invoices title && go build ./...")
  edit("grail.json",'"domain/records.gen.go", "associations": true','"domain/records.gen.go", "associations": true, "tables": ["posts"]')
  fails("grail generate scaffold Tag name:string","--in")
  fails("grail db:generate","belongs to no package")
}
