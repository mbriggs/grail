package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDatabaseVariables(t *testing.T) {
	for name, tt := range map[string]struct {
		env  map[string]string
		want string
	}{
		"url":       {map[string]string{"DATABASE_URL": "postgres:///shop", "PGDATABASE": "other"}, "postgres:///shop"},
		"variables": {map[string]string{"PGDATABASE": "shop"}, fromVariables},
		"only host": {map[string]string{"PGHOST": "db.example.org"}, ""},
	} {
		env := map[string]string{"DATABASE_URL": "", "PGDATABASE": "", "PGHOST": ""}
		for key, value := range tt.env {
			env[key] = value
		}
		if got := (cli{env: env}).databaseURL(); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
	t.Setenv("PGDATABASE", "shop")
	t.Setenv("PGHOST", "db.example.org")
	t.Setenv("PGPASSWORD", "private-credential")
	var out bytes.Buffer
	if err := announceDatabase(&out, fromVariables); err != nil || !strings.Contains(out.String(), `"shop" on db.example.org`) || strings.Contains(out.String(), "private") {
		t.Error(out.String(), err)
	}
	out.Reset()
	if err := announceDatabase(&out, "postgres:///shop"); err != nil || out.Len() != 0 {
		t.Error("named a database that DATABASE_URL already names", out.String(), err)
	}
	t.Setenv("PGPORT", "private-credential")
	if err := announceDatabase(&out, fromVariables); err == nil || strings.Contains(err.Error(), "private") {
		t.Error("got", err)
	}
}
