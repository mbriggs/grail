package pg

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/schema"
)

const constraintSQL = `
 SELECT c.conrelid,c.contype::text,c.conname,
        ARRAY(SELECT coalesce(a.attname::text,'') FROM unnest(c.conkey) WITH ORDINALITY k(num,pos)
          LEFT JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=k.num ORDER BY k.pos),
        coalesce(n.nspname,''),coalesce(r.relname,''),
        ARRAY(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(num,pos)
          JOIN pg_attribute a ON a.attrelid=c.confrelid AND a.attnum=k.num ORDER BY k.pos),
        c.confupdtype::text,c.confdeltype::text,c.condeferrable,c.condeferred,c.convalidated,
        coalesce(pg_get_expr(c.conbin,c.conrelid),'')
 FROM pg_constraint c LEFT JOIN pg_class r ON c.confrelid=r.oid
 LEFT JOIN pg_namespace n ON n.oid=r.relnamespace
 WHERE c.conrelid=ANY($1) AND c.contype IN ('p','f','c')
 ORDER BY c.conrelid,c.conname COLLATE "C"`

var actions = map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}

func constraints(ctx context.Context, tx pgx.Tx, ids []uint32, tables map[uint32]*schema.Table) error {
	rows, err := tx.Query(ctx, constraintSQL, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint32
		var kind, expr string
		var k schema.ForeignKey
		err := rows.Scan(&id, &kind, &k.Name, &k.Columns, &k.ReferencedSchema, &k.ReferencedTable, &k.ReferencedColumns,
			&k.OnUpdate, &k.OnDelete, &k.Deferrable, &k.InitiallyDeferred, &k.Validated, &expr)
		if err != nil {
			return err
		}
		t := tables[id]
		switch kind {
		case "p":
			t.PrimaryKey = k.Columns
		case "f":
			k.OnUpdate, k.OnDelete = actions[k.OnUpdate], actions[k.OnDelete]
			t.ForeignKeys = append(t.ForeignKeys, k)
		case "c":
			t.Checks = append(t.Checks, schema.Check{Name: k.Name, Expression: expr, Validated: k.Validated, Columns: k.Columns})
		}
	}
	return rows.Err()
}

func indexes(ctx context.Context, tx pgx.Tx, ids []uint32, tables map[uint32]*schema.Table) error {
	rows, err := tx.Query(ctx, `
 SELECT i.indrelid,c.relname,m.amname,i.indisprimary,i.indisunique,i.indisvalid,
        ARRAY(SELECT pg_get_indexdef(c.oid,k,false) FROM generate_series(1,i.indnkeyatts) k ORDER BY k),
        ARRAY(SELECT coalesce(a.attname::text,'') FROM unnest(i.indkey) WITH ORDINALITY k(num,pos)
              LEFT JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.num
              WHERE k.pos<=i.indnkeyatts ORDER BY k.pos),
        coalesce(pg_get_expr(i.indpred,i.indrelid),''),pg_get_indexdef(c.oid),
        EXISTS (SELECT FROM generate_series(0,i.indnkeyatts-1) n
          LEFT JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=i.indkey[n]
          JOIN pg_attribute ia ON ia.attrelid=i.indexrelid AND ia.attnum=n+1
          JOIN pg_type it ON it.oid=ia.atttypid
          JOIN pg_opclass o ON o.oid=i.indclass[n]
          WHERE NOT o.opcdefault OR i.indcollation[n]<>coalesce(a.attcollation,it.typcollation)),
        EXISTS (SELECT FROM generate_series(0,i.indnkeyatts-1) n
          LEFT JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=i.indkey[n]
          JOIN pg_attribute ia ON ia.attrelid=i.indexrelid AND ia.attnum=n+1
          JOIN pg_type it ON it.oid=ia.atttypid
          JOIN pg_opclass o ON o.oid=i.indclass[n]
          LEFT JOIN pg_collation ic ON ic.oid=i.indcollation[n]
          LEFT JOIN pg_collation ac ON ac.oid=coalesce(a.attcollation,it.typcollation)
          WHERE NOT o.opcdefault OR (i.indcollation[n]<>coalesce(a.attcollation,it.typcollation)
            AND NOT (ic.collisdeterministic AND ac.collisdeterministic))),
        coalesce(u.conname,''),NOT i.indimmediate,
        ARRAY(SELECT
          CASE WHEN i.indkey[n]=0 THEN '('||pg_get_indexdef(c.oid,n+1,false)||')'
               ELSE quote_ident(a.attname) END ||
          CASE WHEN coll.oid IS NULL THEN '' ELSE format(' COLLATE %I.%I',cn.nspname,coll.collname) END ||
          CASE WHEN o.opcdefault THEN '' ELSE format(' %I.%I',op.nspname,o.opcname) END
          FROM generate_series(0,i.indnkeyatts-1) n
          LEFT JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=i.indkey[n]
          LEFT JOIN pg_collation coll ON coll.oid=i.indcollation[n]
          LEFT JOIN pg_namespace cn ON cn.oid=coll.collnamespace
          JOIN pg_opclass o ON o.oid=i.indclass[n]
          JOIN pg_namespace op ON op.oid=o.opcnamespace
          WHERE i.indisunique AND i.indisvalid AND i.indimmediate AND u.oid IS NULL ORDER BY n)
 FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_am m ON m.oid=c.relam
 LEFT JOIN pg_constraint u ON u.conindid=i.indexrelid AND u.conrelid=i.indrelid AND u.contype IN ('p','u')
 WHERE i.indrelid=ANY($1) ORDER BY i.indrelid,c.relname COLLATE "C"`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint32
		var idx schema.Index
		var target []string
		if err := rows.Scan(&id, &idx.Name, &idx.Method, &idx.Primary, &idx.Unique, &idx.Valid, &idx.Keys, &idx.Columns, &idx.Predicate, &idx.Definition, &idx.NonstandardOrder, &idx.NonstandardEquality, &idx.Constraint, &idx.Deferrable, &target); err != nil {
			return err
		}
		idx.Partial = idx.Predicate != ""
		if len(target) > 0 {
			idx.ConflictTarget = "(" + strings.Join(target, ", ") + ")"
			if idx.Partial {
				idx.ConflictTarget += " WHERE " + idx.Predicate
			}
		}
		tables[id].Indexes = append(tables[id].Indexes, idx)
	}
	return rows.Err()
}
