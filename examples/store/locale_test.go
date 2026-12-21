package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRegionalEditor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	records := pg.Open(db)
	product, err := (inventory.ProductInput{Name: "Thé"}).Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, product.ID, "buyer@example.org"))
	b := browser{handler: web.Routes(records)}
	const edit = "/products/1/edit?locale=fr-CA"
	const path = "/products/1?locale=fr-CA"
	page := b.request(t, "GET", edit, nil, 200).Body.String()
	for _, want := range []string{`lang="fr-CA"`, "Modifier le produit", "Nom du produit", "Quantité en stock", "Enregistrer"} {
		if !strings.Contains(page, want) {
			t.Fatal(want, page)
		}
	}
	fields := editFields(t, page, path)
	fields.Set("product[name]", " ")
	fields.Set("product[inventory_count]", "douze")
	failed := b.request(t, "POST", path, fields, 422)
	webtest.AssertValue(t, failed, "product[inventory_count]", "douze")
	webtest.AssertText(t, failed, "Entrez un nom de produit.")
	webtest.AssertText(t, failed, "Entrez un nombre entier.")
	plainResponse := b.request(t, "POST", "/products/1", fields, 422)
	webtest.AssertValue(t, plainResponse, "product[inventory_count]", "douze")
	plain := plainResponse.Body.String()
	if !strings.Contains(plain, "Enter a whole number") || strings.Contains(plain, "Entrez un nombre") {
		t.Fatal(plain)
	}
	fields.Set("product[name]", "Rejected")
	for _, tc := range []struct {
		message string
		count   []string
	}{
		{count: []string{"-1"}, message: "La quantité en stock ne peut pas être négative."},
		{count: []string{"3", "4"}, message: "Soumettez une seule valeur."},
	} {
		fields["product[inventory_count]"] = tc.count
		page := b.request(t, "POST", path, fields, 422).Body.String()
		if !strings.Contains(page, tc.message) || strings.Contains(page, "Entrez un nombre entier.") {
			t.Errorf("missing %q in %s", tc.message, page)
		}
	}
	saved, err := inventory.Products.Find(ctx, records, product.ID)
	check(t, err)
	if saved.Name != product.Name || saved.InventoryCount != 0 || saved.LockVersion != product.LockVersion {
		t.Fatal("rejected form changed product", saved)
	}
	var queued bool
	check(t, db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM grail_jobs.pending) OR EXISTS(SELECT FROM grail_jobs.batches)").Scan(&queued))
	if queued {
		t.Fatal("rejected edit enqueued a restock")
	}
	fields = editFields(t, failed.Body.String(), path)
	fields.Set("product[name]", "Thé")
	fields.Set("product[inventory_count]", "12")
	b.request(t, "POST", path, fields, http.StatusSeeOther)
	stale := b.request(t, "POST", path, fields, 409).Body.String()
	if !strings.Contains(stale, edit) || !strings.Contains(stale, "Ce produit a changé") {
		t.Fatal(stale)
	}
	plain = b.request(t, "POST", "/products/1", fields, 409).Body.String()
	if !strings.Contains(plain, `href="/products/1/edit"`) || !strings.Contains(plain, "This product changed") || strings.Contains(plain, "Ce produit a changé") {
		t.Fatal(plain)
	}
	if english := b.request(t, "GET", "/products/1/edit", nil, 200).Body.String(); !strings.Contains(english, "Edit product") || !strings.Contains(english, `<html lang="en">`) {
		t.Fatal(english)
	}
	worker, err := job.WithEnvironment(ctx, job.Environment{Locale: "ja", TimeZone: "Asia/Tokyo"})
	check(t, err)
	attempts := 0
	provider := inventory.RestockMailer{Origin: "https://shop.test", From: "shop@example.org", Send: func(ctx context.Context, wire []byte) error {
		attempts++
		if job.CurrentEnvironment(ctx).Locale != "fr-CA" || job.Location(ctx).String() != "America/Toronto" {
			t.Error(job.CurrentEnvironment(ctx))
		}
		return inventory.ErrMailUnavailable
	}}
	for range 2 {
		worked, deliverOneErr := pollRestock(worker, records, provider)
		if !worked || !errors.Is(deliverOneErr, inventory.ErrMailUnavailable) {
			t.Fatal(worked, deliverOneErr)
		}
	}
	if attempts != 2 {
		t.Fatal(attempts)
	}
	callbacks, callbackErr := job.BatchCallbacks(records, inventory.RestockCallback())
	check(t, callbackErr)
	worked, err := callbacks(worker)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	var finished time.Time
	check(t, db.QueryRow(ctx, "SELECT finished_at FROM grail_jobs.batches").Scan(&finished))
	worked, err = pollRestockFailure(worker, records)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	letters, err := deliveries.All(ctx, records)
	check(t, err)
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	if len(letters) != 1 || letters[0].Subject != "Échec des avis de retour en stock pour Thé" || !strings.Contains(letters[0].Body, finished.In(zone).Format("2006-01-02 à 15 h 04 MST")) || !strings.Contains(letters[0].Body, "1 avis non livré sur 1") {
		t.Fatal(letters)
	}
	if job.CurrentEnvironment(worker).Locale != "ja" || job.Location(worker).String() != "Asia/Tokyo" {
		t.Fatal("worker environment leaked")
	}
}

// Two editors share one handler, queue and callback worker. Each product
// has two buyers. Staff copy follows the editor, buyer copy stays English.
func TestConcurrentEditors(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	records := pg.Open(db)
	routes := web.Routes(records)
	t.Run("editors", func(t *testing.T) {
		for _, tc := range []struct{ name, query, invalid string }{
			{"Coffee", "", "Stock cannot be negative."},
			{"Thé", "?locale=fr-CA", "La quantité en stock ne peut pas être négative."},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				p, err := (inventory.ProductInput{Name: tc.name}).Save(ctx, records, 0)
				check(t, err)
				for _, buyer := range []string{"one@example.org", "two@example.org"} {
					check(t, inventory.Subscribe(ctx, records, p.ID, buyer))
				}
				b := browser{handler: routes}
				path := fmt.Sprintf("/products/%d", p.ID)
				page := b.request(t, "GET", path+"/edit"+tc.query, nil, 200).Body.String()
				fields := editFields(t, page, path+tc.query)
				fields.Set("product[name]", tc.name)
				fields.Set("product[inventory_count]", "-1")
				rejected := b.request(t, "POST", path+tc.query, fields, 422)
				webtest.AssertValue(t, rejected, "product[inventory_count]", "-1")
				webtest.AssertText(t, rejected, tc.invalid)
				fields.Set("product[inventory_count]", "3")
				b.request(t, "POST", path+tc.query, fields, 303)
			})
		}
	})
	ctx := t.Context()
	worker, err := job.WithEnvironment(ctx, job.Environment{Locale: "fr-CA", TimeZone: "America/Toronto"})
	check(t, err)
	provider := inventory.RestockMailer{Origin: "https://shop.test", From: "shop@example.org", Send: func(ctx context.Context, wire []byte) error {
		msg, readMessageErr := mail.ReadMessage(bytes.NewReader(wire))
		check(t, readMessageErr)
		subject, readMessageErr := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		check(t, readMessageErr)
		want := map[string]string{"en": "Coffee is back in stock", "fr-CA": "Thé is back in stock"}[job.CurrentEnvironment(ctx).Locale]
		if want == "" || subject != want {
			t.Fatalf("got %q, want %q", subject, want)
		}
		return inventory.ErrMailUnavailable
	}}
	for range 8 {
		if worked, deliverOneErr := pollRestock(worker, records, provider); !worked || !errors.Is(deliverOneErr, inventory.ErrMailUnavailable) {
			t.Fatal(worked, deliverOneErr)
		}
	}
	poll, callbackErr := job.BatchCallbacks(records, inventory.RestockCallback())
	check(t, callbackErr)
	for range 2 {
		if ok, pollErr := poll(worker); !ok || pollErr != nil {
			t.Fatal(ok, pollErr)
		}
		if ok, deliverRestockFailureErr := pollRestockFailure(worker, records); !ok || deliverRestockFailureErr != nil {
			t.Fatal(ok, deliverRestockFailureErr)
		}
	}
	letters, err := deliveries.All(ctx, records)
	check(t, err)
	want := map[string]string{
		"Restock delivery failures for Coffee":       "2 notifications out of 2",
		"Échec des avis de retour en stock pour Thé": "2 avis non livrés sur 2",
	}
	for _, letter := range letters {
		phrase, ok := want[letter.Subject]
		if !ok || !strings.Contains(letter.Body, phrase) {
			t.Fatal(letter)
		}
		delete(want, letter.Subject)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
