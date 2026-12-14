package schema

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Function returns SETOF its owning Table. Arguments are in call order.
type Function struct {
	Name      string
	Arguments []Column
}

// Match the result row type by OID, never by a naming convention. Exclude
// extension code and variadic functions. Each overload has its own OID.
const functionSQL = `
 WITH RECURSIVE funcs AS (
 SELECT p.oid,p.proname,p.proargtypes,p.proargnames,c.oid AS rel
 FROM pg_proc p JOIN pg_class c ON c.reltype=p.prorettype
 JOIN pg_namespace n ON n.oid=p.pronamespace
 WHERE c.oid=ANY($1) AND n.nspname=$2 AND p.prokind='f' AND p.proretset
 AND p.provariadic=0 AND p.proargmodes IS NULL
 AND NOT EXISTS (SELECT FROM pg_depend d WHERE d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.deptype='e')
 ), args AS (
 SELECT f.oid,k.pos,k.typ AS declared,k.typ AS base,false AS is_array
 FROM funcs f CROSS JOIN LATERAL unnest(f.proargtypes) WITH ORDINALITY k(typ,pos)
 UNION ALL
 SELECT a.oid,a.pos,a.declared,CASE WHEN t.typtype='d' THEN t.typbasetype ELSE t.typelem END,
        a.is_array OR t.typtype<>'d'
 FROM args a JOIN pg_type t ON t.oid=a.base
 WHERE t.typtype='d' OR (t.typcategory='A' AND t.typelem<>0)
 )
 SELECT f.rel,f.oid,f.proname,coalesce(f.proargnames[a.pos],''),coalesce(format_type(d.oid,NULL),''),
        coalesce(dn.nspname,''),coalesce(d.typname,''),coalesce(n.nspname,''),coalesce(t.typname,''),
        ` + typeExtensionSQL + `,coalesce(a.is_array,false),
        CASE WHEN t.typtype='e' THEN ARRAY(SELECT enumlabel::text FROM pg_enum WHERE enumtypid=t.oid ORDER BY enumsortorder) END
 FROM funcs f LEFT JOIN args a ON a.oid=f.oid
 LEFT JOIN pg_type d ON d.oid=a.declared LEFT JOIN pg_namespace dn ON dn.oid=d.typnamespace
 LEFT JOIN pg_type t ON t.oid=a.base LEFT JOIN pg_namespace n ON n.oid=t.typnamespace
 WHERE a.oid IS NULL OR (t.typtype<>'d' AND NOT (t.typcategory='A' AND t.typelem<>0))
 ORDER BY f.rel,f.proname COLLATE "C",pg_get_function_identity_arguments(f.oid) COLLATE "C",a.pos`

func functions(ctx context.Context, tx pgx.Tx, namespace string, ids []uint32, tables map[uint32]*Table) error {
	rows, err := tx.Query(ctx, functionSQL, ids, namespace)
	if err != nil {
		return fmt.Errorf("functions: %w", err)
	}
	defer rows.Close()
	var prev uint32
	for rows.Next() {
		var id, oid uint32
		var name string
		var c Column
		if err := rows.Scan(&id, &oid, &name, &c.Name, &c.SQLType, &c.DeclaredTypeSchema, &c.DeclaredType, &c.TypeSchema, &c.Type, &c.TypeExtension, &c.Array, &c.EnumValues); err != nil {
			return err
		}
		t := tables[id]
		if oid != prev {
			t.Functions = append(t.Functions, Function{Name: name})
			prev = oid
		}
		if c.Type != "" {
			f := &t.Functions[len(t.Functions)-1]
			f.Arguments = append(f.Arguments, c)
		}
	}
	return rows.Err()
}
