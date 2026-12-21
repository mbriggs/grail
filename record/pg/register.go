package pg

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RegisterTypes loads database-specific types on each new connection. Generated
// callers pass extension names mapped to their schema, then qualified names of
// dependent arrays, domains, and custom types.
func RegisterTypes(ctx context.Context, conn *pgx.Conn, extensions map[string]string, derived ...string) error {
	if len(extensions) > 0 {
		if err := registerExtensions(ctx, conn, extensions); err != nil {
			return err
		}
	}
	if len(derived) == 0 {
		return nil
	}
	types, err := conn.LoadTypes(ctx, derived)
	if err != nil {
		return err
	}
	// LoadTypes registers the types it found and silently skips missing
	// names. Check this query's results, since the connection may still
	// have a codec for a type that disappeared after an earlier call.
	loaded := make(map[string]bool, len(types))
	for _, typ := range types {
		loaded[typ.Name] = true
	}
	for _, name := range derived {
		if !loaded[name] {
			return fmt.Errorf("record: missing PostgreSQL derived type %q", name)
		}
	}
	return nil
}

// Resolve all base OIDs before loading derived types. Preserve the offending
// position on an ownership mismatch so the error identifies the missing type.
func registerExtensions(ctx context.Context, conn *pgx.Conn, extensions map[string]string) error {
	const lookup = "SELECT ARRAY(SELECT coalesce(t.oid,0::pg_catalog.oid) FROM pg_catalog.unnest($1::pg_catalog.text[]) WITH ORDINALITY r(ref,pos) " +
		"LEFT JOIN pg_catalog.pg_type t ON t.oid=r.ref::pg_catalog.regtype AND t.typtype='b' AND EXISTS (" +
		"SELECT FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid=d.refobjid " +
		"WHERE d.classid='pg_catalog.pg_type'::pg_catalog.regclass AND d.objid=t.oid AND d.objsubid=0 " +
		"AND d.refclassid='pg_catalog.pg_extension'::pg_catalog.regclass AND d.deptype='e' AND e.extname=t.typname) ORDER BY r.pos)"
	names := slices.Sorted(maps.Keys(extensions))
	refs := make([]string, len(names))
	bases := make([]pgtype.Type, len(names))
	for i, name := range names {
		refs[i] = pgx.Identifier{extensions[name], name}.Sanitize()
		bases[i].Name = extensions[name] + "." + name
		switch name {
		case "ltree":
			bases[i].Codec = pgtype.LtreeCodec{}
		case "hstore":
			bases[i].Codec = pgtype.HstoreCodec{}
		case "citext":
			bases[i].Codec = pgtype.TextCodec{}
		default:
			return fmt.Errorf("record: unknown PostgreSQL extension %q", name)
		}
	}
	var ids []uint32
	if err := conn.QueryRow(ctx, lookup, refs).Scan(&ids); err != nil {
		return err
	}
	if len(ids) != len(bases) {
		return fmt.Errorf("record: expected %d base types, got %d", len(bases), len(ids))
	}
	for i, id := range ids {
		if id == 0 {
			return fmt.Errorf("record: expected extension-owned base type %s", bases[i].Name)
		}
		bases[i].OID = id
	}
	for i := range bases {
		if _, ok := conn.TypeMap().TypeForOID(bases[i].OID); !ok {
			conn.TypeMap().RegisterType(&bases[i])
		}
	}
	return nil
}
