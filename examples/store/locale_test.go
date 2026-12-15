package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
)

func TestRegionalEditor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	product, err := (inventory.ProductInput{Name: "Thé"}).Save(ctx, db, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, db, product.ID, "buyer@example.org"))
	b := browser{handler: web.Routes(db)}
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
	failed := b.request(t, "POST", path, fields, 422).Body.String()
	for _, want := range []string{`value="douze"`, "Entrez un nom de produit.", "Entrez un nombre entier."} {
		if !strings.Contains(failed, want) {
			t.Fatal(want, failed)
		}
	}
	plain := b.request(t, "POST", "/products/1", fields, 422).Body.String()
	if !strings.Contains(plain, "Enter a whole number") || !strings.Contains(plain, `value="douze"`) || strings.Contains(plain, "Entrez un nombre") {
		t.Fatal(plain)
	}
	fields.Set("product[name]", "Rejected")
	for _, tc := range []struct {
		count   []string
		message string
	}{
		{[]string{"-1"}, "La quantité en stock ne peut pas être négative."},
		{[]string{"3", "4"}, "Soumettez une seule valeur."},
	} {
		fields["product[inventory_count]"] = tc.count
		page := b.request(t, "POST", path, fields, 422).Body.String()
		if !strings.Contains(page, tc.message) || strings.Contains(page, "Entrez un nombre entier.") {
			t.Errorf("missing %q in %s", tc.message, page)
		}
	}
	saved, err := inventory.Products.Find(ctx, db, product.ID)
	check(t, err)
	if saved.Name != product.Name || saved.InventoryCount != 0 || saved.LockVersion != product.LockVersion {
		t.Fatal("rejected form changed product", saved)
	}
	var queued bool
	check(t, db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM grail_jobs.pending) OR EXISTS(SELECT FROM grail_jobs.batches)").Scan(&queued))
	if queued {
		t.Fatal("rejected edit enqueued a restock")
	}
	fields = editFields(t, failed, path)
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
		worked, err := provider.DeliverOne(worker, db)
		if !worked || !errors.Is(err, inventory.ErrMailUnavailable) {
			t.Fatal(worked, err)
		}
	}
	if attempts != 2 {
		t.Fatal(attempts)
	}
	worked, err := inventory.RestockCallbacks(db)(worker)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	var finished time.Time
	check(t, db.QueryRow(ctx, "SELECT finished_at FROM grail_jobs.batches").Scan(&finished))
	worked, err = inventory.DeliverRestockFailure(worker, db)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	letters, err := mailer.All(ctx, db)
	check(t, err)
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	if len(letters) != 1 || letters[0].Subject != "Échec des avis de retour en stock pour Thé" || !strings.Contains(letters[0].Body, finished.In(zone).Format("2006-01-02 à 15 h 04 MST")) || !strings.Contains(letters[0].Body, "1 sur 1") {
		t.Fatal(letters)
	}
	if job.CurrentEnvironment(worker).Locale != "ja" || job.Location(worker).String() != "Asia/Tokyo" {
		t.Fatal("worker environment leaked")
	}
}
