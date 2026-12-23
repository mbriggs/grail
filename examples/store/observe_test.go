package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRestockTrace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := testdb.Postgres(t, os.DirFS("db/migrate")).Config()
	cfg.ConnConfig.Tracer = queryLog{logger}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer db.Close()
	records := pg.Wrap(db)
	product, err := (inventory.ProductInput{Name: "private-product"}).Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, product.ID, "private-buyer@example.org"))
	client := webtest.New(t, observeRequests(web.Routes(records), logger), "https://shop.test")
	page := client.Get("/products/1/edit?locale=fr-CA", 200)
	fields := editFields(t, page.Body.String(), "/products/1?locale=fr-CA")
	fields.Set("authenticity_token", webtest.Token(t, page))
	fields.Set("product[name]", product.Name)
	fields.Set("product[inventory_count]", "1")
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	r := httptest.NewRequestWithContext(request, "POST", "/products/1?locale=fr-CA&secret=private-query", strings.NewReader(fields.Encode()))
	r.Header.Set("X-Request-ID", "private-supplied")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logs.Reset()
	id := client.Do(r, 303).Header().Get("X-Request-ID")
	cancel()
	if id == "" || id == page.Header().Get("X-Request-ID") || strings.Contains(id, "private") {
		t.Fatal("missing, reused or client-supplied request ID")
	}
	worker := job.WithLogging(ctx, logger)
	var jobID int64
	deliveries := 0
	m := inventory.RestockMailer{Origin: "https://shop.test", From: "alerts@example.org", Send: func(ctx context.Context, _ []byte) error {
		deliveries++
		e, ok := job.Current(ctx)
		if !ok || e.Attempt != deliveries || ctx.Err() != nil || job.CurrentEnvironment(ctx).RequestID != id {
			t.Error("missing or canceled delivery context")
		}
		if deliveries == 1 {
			jobID = e.JobID
			return fmt.Errorf("private-provider: %w", inventory.ErrMailUnavailable)
		}
		if e.JobID != jobID {
			t.Error("changed job identity")
		}
		return nil
	}}
	for _, want := range []error{inventory.ErrMailUnavailable, nil} {
		worked, err := pollRestock(worker, records, m)
		if !worked || !errors.Is(err, want) {
			t.Fatal(worked, err)
		}
	}
	if deliveries != 2 || job.CurrentEnvironment(worker).RequestID != "" {
		t.Fatal(deliveries, job.CurrentEnvironment(worker))
	}
	if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), fields.Get("authenticity_token")) {
		t.Fatal("leaked private data")
	}
	seen := map[string]int{}
	for line := range bytes.Lines(logs.Bytes()) {
		var event struct {
			Msg, Event string
			ID         string `json:"request_id"`
			Job        int64  `json:"job_id"`
			Attempt    int
		}
		check(t, json.Unmarshal(line, &event))
		if event.Msg == "application error" && event.Job != jobID {
			t.Fatalf("failure lost job ID %d: %s", jobID, line)
		}
		if event.Event == "claim" {
			continue // The worker has not decoded the job yet.
		}
		if event.ID != id || (event.Job != 0 && event.Job != jobID) {
			t.Fatalf("misattributed %s %s", event.Msg, event.Event)
		}
		key := event.Msg
		if key == "job" {
			key = event.Event
		}
		seen[fmt.Sprintf("%s/%d", key, event.Attempt)]++
	}
	for _, key := range []string{"request/0", "sql/0", "enqueue_all/0", "started/1", "sql/1", "application error/1", "retry_scheduled/1", "started/2", "sql/2", "completed/2"} {
		if seen[key] == 0 {
			t.Fatalf("missing %s in %v", key, seen)
		}
	}
}
