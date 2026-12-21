package pg_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestRegisterTypes(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t)
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `
        CREATE SCHEMA extensions;
        CREATE EXTENSION hstore WITH SCHEMA extensions;
        CREATE EXTENSION citext WITH SCHEMA extensions;
        CREATE EXTENSION ltree WITH SCHEMA extensions;
        CREATE DOMAIN public.path AS extensions.ltree;
        CREATE TYPE public.ltree AS ENUM ('unrelated');
    `)
	if err != nil {
		t.Fatal(err)
	}
	native := conn.Conn()
	// A same-named application type must not receive the extension codec.
	extensions := map[string]string{"citext": "extensions", "hstore": "extensions", "ltree": "public"}
	if err = pg.RegisterTypes(ctx, native, extensions); err == nil || !strings.Contains(err.Error(), "expected extension-owned base type public.ltree") {
		t.Fatalf("wrong extension owner: %v", err)
	}
	for _, name := range []string{"extensions.citext", "extensions.hstore", "public.ltree"} {
		if _, ok := native.TypeMap().TypeForName(name); ok {
			t.Fatalf("partial registration of %s", name)
		}
	}
	extensions["ltree"] = "extensions"
	if err = pg.RegisterTypes(ctx, native, extensions, "public.path", "extensions._citext", "extensions._hstore"); err != nil {
		t.Fatal(err)
	}
	var path string
	var labels []string
	var props []pgtype.Hstore
	err = conn.QueryRow(ctx, `SELECT 'Top.Blue'::public.path, ARRAY['Tea','Coffee']::extensions.citext[], ARRAY['"key"=>"value"']::extensions.hstore[]`).Scan(&path, &labels, &props)
	if err != nil {
		t.Fatal(err)
	}
	if path != "Top.Blue" || !slices.Equal(labels, []string{"Tea", "Coffee"}) || len(props) != 1 || props[0]["key"] == nil || *props[0]["key"] != "value" {
		t.Fatal(path, labels, props)
	}
	before, ok := native.TypeMap().TypeForName("extensions.hstore")
	if !ok {
		t.Fatal("missing hstore codec")
	}
	if err := pg.RegisterTypes(ctx, native, extensions); err != nil {
		t.Fatal(err)
	}
	if after, _ := native.TypeMap().TypeForName("extensions.hstore"); after != before {
		t.Fatal("replaced an existing codec")
	}
}

func TestRegisterTypesErrors(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t)
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	native := conn.Conn()
	if err := pg.RegisterTypes(ctx, native, map[string]string{"unknown": "public"}); err == nil || !strings.Contains(err.Error(), "unknown PostgreSQL extension") {
		t.Fatal(err)
	}
	if err := pg.RegisterTypes(ctx, native, map[string]string{"ltree": "missing"}); err == nil {
		t.Fatal("accepted a missing extension")
	}
	if _, err := conn.Exec(ctx, "CREATE DOMAIN public.price AS integer"); err != nil {
		t.Fatal(err)
	}
	if err := pg.RegisterTypes(ctx, native, nil, "public.price"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "DROP DOMAIN public.price"); err != nil {
		t.Fatal(err)
	}
	if err := pg.RegisterTypes(ctx, native, nil, "pg_catalog._text", "public.price"); err == nil || !strings.Contains(err.Error(), "public.price") {
		t.Fatalf("accepted a dropped type with a cached codec: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := pg.RegisterTypes(canceled, native, nil, "pg_catalog._text"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled type lookup: %v", err)
	}
}
