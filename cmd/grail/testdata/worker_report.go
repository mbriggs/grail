package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestWorkerReport(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("RESET_KEY", strings.Repeat("ab", 32))
	t.Setenv("RESET_OUTBOX", t.TempDir())
	t.Setenv("RESET_ORIGIN", "https://shop.example")
	t.Setenv("RESET_FROM", "reset@shop.example")
	var logs bytes.Buffer
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "private-job-secret") {
		t.Fatal("logged job contents")
	}
	for _, field := range []string{"source=application.active_job", "queue=passwords.reset", "attempt=1", "job_id="} {
		if !strings.Contains(logs.String(), field) {
			t.Fatalf("missing %s in %q", field, logs.String())
		}
	}
}
