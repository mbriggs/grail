// Package schema describes relational catalog metadata independently of Go naming
// and type choices. All names are unquoted database identifiers.
package schema

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Engine identifies the catalog that supplied native declarations.
type Engine string

const (
	PostgreSQL Engine = "postgresql"
	SQLite     Engine = "sqlite"
)

// Table describes a table, partitioned parent, view or materialized view. PrimaryKey is in key order.
type Table struct {
	Engine                Engine `json:",omitempty"`
	Schema, Name, Comment string
	Kind                  string
	Definition            string `json:",omitempty"`
	WithoutRowID          bool   `json:",omitempty"`
	Strict                bool   `json:",omitempty"`
	Functions             []Function
	Columns               []Column
	PrimaryKey            []string
	ForeignKeys           []ForeignKey
	Indexes               []Index
	Checks                []Check
}

// Column keeps the declared SQL type (including modifiers) and the resolved
// scalar type used for domains and array elements. Expressions are SQL text.
type Column struct {
	Name, SQLType                            string
	DomainBase                               string // Resolved SQL declaration for a scalar domain column, including modifiers.
	DeclaredTypeSchema, DeclaredType         string
	Sequence                                 string
	TypeSchema, Type                         string
	TypeExtension                            string `json:",omitempty"` // PostgreSQL extension owning the resolved scalar type.
	Nullable, Array                          bool
	EnumValues                               []string
	Default, Identity, Generated, Expression string
	Comment                                  string
}

// ForeignKey pairs Columns[i] with ReferencedColumns[i], including composite keys.
type ForeignKey struct {
	Name                                     string
	Columns                                  []string
	ReferencedSchema, ReferencedTable        string
	ReferencedColumns                        []string
	OnUpdate, OnDelete                       string
	Deferrable, InitiallyDeferred, Validated bool
}

// Index.Keys includes expressions in key order and excludes INCLUDE columns.
type Index struct {
	Name, Method           string
	Primary, Unique, Valid bool
	Partial                bool     `json:",omitempty"`
	Collations             []string `json:",omitempty"`
	NonstandardOrder       bool     `json:",omitempty"`
	// PostgreSQL index equality may differ from a plain column comparison.
	NonstandardEquality bool `json:",omitempty"`
	Keys                []string
	// Columns lists underlying key column names, with an empty entry for each expression.
	Columns               []string
	Predicate, Definition string
	// A unique arbiter is either a PostgreSQL constraint or the native
	// inference clause, including parentheses and any partial predicate.
	Constraint     string `json:",omitempty"`
	Deferrable     bool   `json:",omitempty"`
	ConflictTarget string `json:",omitempty"`
}

// Check describes a named PostgreSQL check constraint.
type Check struct {
	Name, Expression string
	Validated        bool
	// Columns lists referenced attributes in catalog order. An empty name
	// represents a whole-row reference (attribute zero in pg_constraint).
	Columns []string `json:",omitempty"`
}

// Inspect reads one namespace under a single consistent snapshot. Extension
// tables, partition children, and Grail's public bookkeeping tables are excluded.
func Inspect(ctx context.Context, conn *pgx.Conn, namespace string) ([]Table, error) {
	tables := []Table{}
	err := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// Keep deparsed literals independent of session defaults.
		if _, err := tx.Exec(ctx, `SET LOCAL search_path = pg_catalog;
 SET LOCAL extra_float_digits = 3;
 SET LOCAL bytea_output = 'hex';
 SET LOCAL DateStyle = 'ISO, YMD';
 SET LOCAL IntervalStyle = 'postgres';
 SET LOCAL TIME ZONE 'UTC';
 SET LOCAL standard_conforming_strings = on`); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname=$1)", namespace).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("unknown schema %q", namespace)
		}
		rows, err := tx.Query(ctx, `
 SELECT c.oid,c.relname,CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' ELSE 'table' END,coalesce(obj_description(c.oid,'pg_class'),'')
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=$1 AND c.relkind IN ('r','p','v','m') AND NOT c.relispartition
 AND NOT (n.nspname='public' AND c.relname IN ('schema_migrations','grail_metadata'))
 AND NOT EXISTS (SELECT FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.deptype='e')
 ORDER BY c.relname COLLATE "C"`, namespace)
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []uint32
		for rows.Next() {
			var id uint32
			t := Table{Engine: PostgreSQL, Schema: namespace}
			if err := rows.Scan(&id, &t.Name, &t.Kind, &t.Comment); err != nil {
				return err
			}
			ids = append(ids, id)
			tables = append(tables, t)
		}
		if err := rows.Err(); err != nil || len(ids) == 0 {
			return err
		}
		byID := make(map[uint32]*Table, len(ids))
		for i, id := range ids {
			byID[id] = &tables[i]
		}
		if err := columns(ctx, tx, ids, byID); err != nil {
			return fmt.Errorf("columns: %w", err)
		}
		if err := constraints(ctx, tx, ids, byID); err != nil {
			return fmt.Errorf("constraints: %w", err)
		}
		if err := indexes(ctx, tx, ids, byID); err != nil {
			return fmt.Errorf("indexes: %w", err)
		}
		return functions(ctx, tx, namespace, ids, byID)
	})
	if err != nil {
		return nil, fmt.Errorf("inspect %q: %w", namespace, err)
	}
	return tables, nil
}

// Both columns and function arguments resolve domains and arrays to t.
// Only an extension membership dependency identifies the owner.
const typeExtensionSQL = `coalesce((SELECT e.extname FROM pg_depend dep
 JOIN pg_extension e ON e.oid=dep.refobjid
 WHERE dep.classid='pg_type'::regclass AND dep.objid=t.oid AND dep.objsubid=0
 AND dep.refclassid='pg_extension'::regclass AND dep.deptype='e'),'')`

// Follow domain and array links by OID. A leading underscore on a type name
// alone is insufficient to identify a PostgreSQL array.
const columnSQL = `
 WITH RECURSIVE types AS (
   SELECT a.attrelid, a.attnum, a.atttypid AS oid, false AS is_array,
          a.atttypmod AS typmod, a.attnotnull AS required, NULL::text COLLATE "C" AS domain_default
   FROM pg_attribute a WHERE a.attrelid=ANY($1) AND a.attnum>0 AND NOT a.attisdropped
   UNION ALL
   SELECT x.attrelid,x.attnum,
          CASE WHEN t.typtype='d' THEN t.typbasetype ELSE t.typelem END,
          x.is_array OR t.typtype<>'d',
          CASE WHEN t.typtype='d' THEN t.typtypmod ELSE x.typmod END,
          x.required OR (NOT x.is_array AND t.typnotnull),
          coalesce(x.domain_default,CASE WHEN NOT x.is_array THEN pg_get_expr(t.typdefaultbin,0) END)
   FROM types x JOIN pg_type t ON t.oid=x.oid
   WHERE t.typtype='d' OR (t.typcategory='A' AND t.typelem<>0)
 )
 SELECT x.attrelid,a.attname,format_type(a.atttypid,a.atttypmod),dn.nspname,dt.typname,
        CASE WHEN a.attidentity<>'' OR d.oid IS NOT NULL THEN
        coalesce(pg_get_serial_sequence(x.attrelid::regclass::text,a.attname),'') ELSE '' END,
        n.nspname,t.typname,` + typeExtensionSQL + `,NOT x.required,x.is_array,
        CASE WHEN dt.typtype='d' AND NOT x.is_array THEN format_type(x.oid,x.typmod) ELSE '' END,
        CASE WHEN t.typtype='e' THEN ARRAY(SELECT enumlabel::text FROM pg_enum WHERE enumtypid=t.oid ORDER BY enumsortorder) END,
        coalesce(pg_get_expr(d.adbin,d.adrelid),x.domain_default,''),
        CASE a.attidentity WHEN 'a' THEN 'always' WHEN 'd' THEN 'by default' ELSE '' END,
        CASE a.attgenerated WHEN 's' THEN 'stored' WHEN 'v' THEN 'virtual' ELSE '' END,
        coalesce(col_description(x.attrelid,x.attnum),'')
 FROM types x JOIN pg_attribute a ON a.attrelid=x.attrelid AND a.attnum=x.attnum
 JOIN pg_type dt ON dt.oid=a.atttypid JOIN pg_namespace dn ON dn.oid=dt.typnamespace
 JOIN pg_type t ON t.oid=x.oid JOIN pg_namespace n ON n.oid=t.typnamespace
 LEFT JOIN pg_attrdef d ON d.adrelid=x.attrelid AND d.adnum=x.attnum
 WHERE t.typtype<>'d' AND NOT (t.typcategory='A' AND t.typelem<>0)
 ORDER BY x.attrelid,x.attnum`

func columns(ctx context.Context, tx pgx.Tx, ids []uint32, tables map[uint32]*Table) error {
	rows, err := tx.Query(ctx, columnSQL, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint32
		var c Column
		err := rows.Scan(
			&id, &c.Name, &c.SQLType, &c.DeclaredTypeSchema, &c.DeclaredType, &c.Sequence,
			&c.TypeSchema, &c.Type, &c.TypeExtension, &c.Nullable, &c.Array, &c.DomainBase, &c.EnumValues,
			&c.Default, &c.Identity, &c.Generated, &c.Comment,
		)
		if err != nil {
			return err
		}
		if c.Generated != "" {
			c.Expression, c.Default = c.Default, ""
		}
		tables[id].Columns = append(tables[id].Columns, c)
	}
	return rows.Err()
}
