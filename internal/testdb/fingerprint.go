package testdb

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
)

func inspectDatabase(ctx context.Context, dbURL string) (_ dbMeta, failure error) {
	conn, err := connectReset(ctx, dbURL)
	if err != nil {
		return dbMeta{}, err
	}
	defer func() { errtree.Append(&failure, closeAdmin(ctx, conn)) }()

	tables, err := listUserTables(ctx, conn)
	if err != nil {
		return dbMeta{}, err
	}
	seqs, err := listUserSequences(ctx, conn)
	if err != nil {
		return dbMeta{}, err
	}
	// A migration can seed a sequence even when every table is empty.
	// Materialized views cannot be restored by truncating their source tables.
	check := buildCheckSQL(tables, seqs)
	var fp string
	var rows, advanced []bool
	var maxOID uint32
	var materialized bool
	sql := check + ", " + maxOIDExpr + ", EXISTS (SELECT 1 FROM pg_class WHERE relkind = 'm')"
	if err := conn.QueryRow(ctx, sql).Scan(&fp, &rows, &advanced, &maxOID, &materialized); err != nil {
		return dbMeta{}, err
	}
	return dbMeta{
		Tables: tables, Sequences: seqs, Fingerprint: fp, MaxOID: maxOID,
		HasSeeds: materialized || slices.Contains(rows, true) || slices.Contains(advanced, true),
		checkSQL: check,
	}, nil
}

const maxOIDExpr = `GREATEST(
  16383::oid,
  coalesce((SELECT max(oid) FROM pg_namespace WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_class WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_type WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_constraint WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_proc WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_trigger WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_rewrite WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_attrdef WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_enum WHERE oid >= 16384), 0::oid)
)`

func listUserTables(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid >= 16384
		  AND c.relkind IN ('r', 'p')
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		  AND n.nspname NOT LIKE 'pg_temp%'
		  AND NOT (n.nspname = 'public' AND c.relname IN ('schema_migrations', 'grail_metadata'))
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listUserSequences(ctx context.Context, conn *pgx.Conn) ([]seqInfo, error) {
	rows, err := conn.Query(ctx, `
		SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname),
		       s.seqstart,
		       coalesce(quote_ident(tn.nspname) || '.' || quote_ident(tc.relname), '')
		FROM pg_sequence s
		JOIN pg_class c ON c.oid = s.seqrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_depend dep
		  ON dep.objid = s.seqrelid
		 AND dep.classid = 'pg_class'::regclass
		 AND dep.refclassid = 'pg_class'::regclass
		 AND dep.deptype IN ('a', 'i')
		LEFT JOIN pg_class tc ON tc.oid = dep.refobjid
		LEFT JOIN pg_namespace tn ON tn.oid = tc.relnamespace
		WHERE s.seqrelid >= 16384
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		  AND n.nspname NOT LIKE 'pg_temp%'
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seqs []seqInfo
	for rows.Next() {
		var s seqInfo
		if err := rows.Scan(&s.Name, &s.Start, &s.OwnerTable); err != nil {
			return nil, err
		}
		seqs = append(seqs, s)
	}
	return seqs, rows.Err()
}

func buildCheckSQL(tables []string, seqs []seqInfo) string {
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(fingerprintExpr)
	b.WriteString(", ")
	if len(tables) == 0 {
		b.WriteString("'{}'::boolean[]")
	} else {
		b.WriteString("ARRAY[")
		for i, tbl := range tables {
			if i > 0 {
				b.WriteString(", ")
			}
			// Rolled-back writes leave heap and index pages behind. Even
			// with no visible rows these distort later plan measurements.
			fmt.Fprintf(&b, "pg_relation_size(%s) > 0 OR EXISTS (SELECT 1 FROM %s)", pgLiteral(tbl), tbl)
		}
		b.WriteString("]")
	}
	b.WriteString(", ")
	if len(seqs) == 0 {
		b.WriteString("'{}'::boolean[]")
	} else {
		b.WriteString("ARRAY[")
		for i, seq := range seqs {
			if i > 0 {
				b.WriteString(", ")
			}
			// setval(..., false) changes last_value without setting is_called.
			fmt.Fprintf(&b, "(SELECT is_called OR last_value <> %d FROM %s)", seq.Start, seq.Name)
		}
		b.WriteString("]")
	}
	return b.String()
}

func pgLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

const fingerprintExpr = `md5(concat_ws('|',
  (SELECT count(*)::text || ':' || coalesce(max(oid), 0)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text
   FROM pg_namespace
   WHERE nspname NOT IN ('pg_catalog', 'information_schema')
     AND nspname NOT LIKE 'pg_toast%' AND nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(t.oid), 0)::text || ':' || coalesce(max(t.xmin::text::bigint), 0)::text
   FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
   WHERE t.oid >= 16384 AND t.typtype IN ('e', 'd', 'c', 'r')
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(oid), 0)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text
   FROM pg_enum WHERE oid >= 16384),
  (SELECT coalesce(md5(string_agg(
     n.nspname || '.' || c.relname || ':' || c.oid::text || ':' || c.relkind::text || ':' ||
     c.relpersistence::text || ':' || c.relnatts::text || ':' || c.relrowsecurity::text || ':' ||
     c.relforcerowsecurity::text || ':' || coalesce(c.relacl::text, '') || ':' ||
     c.relreplident::text || ':' || coalesce(array_to_string(c.reloptions, ','), '') || ':' ||
     coalesce(c.relpartbound::text, ''),
     ',' ORDER BY c.oid)), '')
   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE c.oid >= 16384
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(a.xmin::text::bigint), 0)::text
   FROM pg_attribute a
   JOIN pg_class c ON c.oid = a.attrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE a.attrelid >= 16384 AND a.attnum > 0
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(d.oid), 0)::text || ':' || coalesce(max(d.xmin::text::bigint), 0)::text
   FROM pg_attrdef d
   JOIN pg_class c ON c.oid = d.adrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE d.adrelid >= 16384
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(con.oid), 0)::text || ':' || coalesce(max(con.xmin::text::bigint), 0)::text
   FROM pg_constraint con JOIN pg_namespace n ON n.oid = con.connamespace
   WHERE con.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(sum(idx.indexrelid::bigint), 0)::text || ':' || coalesce(max(idx.xmin::text::bigint), 0)::text
   FROM pg_index idx
   JOIN pg_class ci ON ci.oid = idx.indexrelid
   JOIN pg_namespace n ON n.oid = ci.relnamespace
   WHERE idx.indexrelid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(p.oid), 0)::text || ':' || coalesce(max(p.xmin::text::bigint), 0)::text
   FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
   WHERE p.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(t.oid), 0)::text || ':' || coalesce(max(t.xmin::text::bigint), 0)::text
   FROM pg_trigger t
   JOIN pg_class c ON c.oid = t.tgrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE t.oid >= 16384 AND NOT t.tgisinternal
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(r.oid), 0)::text || ':' || coalesce(max(r.xmin::text::bigint), 0)::text
   FROM pg_rewrite r
   JOIN pg_class c ON c.oid = r.ev_class
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE r.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(sum(s.seqrelid::bigint), 0)::text || ':' || coalesce(max(s.xmin::text::bigint), 0)::text
   FROM pg_sequence s
   JOIN pg_class c ON c.oid = s.seqrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE s.seqrelid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_policy),
  (SELECT md5(string_agg(d::text, ',' ORDER BY classoid, objoid, objsubid)) FROM pg_description d),
  (SELECT md5(string_agg(a::text, ',' ORDER BY oid)) FROM pg_default_acl a),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_event_trigger),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_statistic_ext),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_collation WHERE oid >= 16384),
  (SELECT count(*)::text FROM pg_stats
   WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
     AND schemaname NOT LIKE 'pg_toast%' AND schemaname NOT LIKE 'pg_temp%'),
  (SELECT coalesce(string_agg(version, ',' ORDER BY version), '') FROM public.schema_migrations),
  (SELECT coalesce(string_agg(key || '=' || value, ',' ORDER BY key), '') FROM public.grail_metadata),
  (SELECT coalesce(string_agg(coalesce(array_to_string(s.setconfig, ','), ''), ',' ORDER BY s.setrole), '')
   FROM pg_db_role_setting s JOIN pg_database db ON db.oid = s.setdatabase
   WHERE db.datname = current_database()),
  (SELECT coalesce(string_agg(extname || ':' || extversion, ',' ORDER BY extname), '')
   FROM pg_extension),
  (SELECT count(*)::text FROM pg_prepared_xacts WHERE database = current_database())
))`
