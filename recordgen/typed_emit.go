package recordgen

import (
	"fmt"
	"strings"
)

func (g *generator) emitQuery(target Target, q *namedQuery) error {
	b := &g.body
	g.imports["context"] = true
	db, exec := "record", "Exec"
	if target == SQLite {
		db, exec = "sqlite", "ExecContext"
		g.imports["github.com/mbriggs/grail/record/sqlite"] = true
		if len(q.params) > 0 {
			g.imports["database/sql"] = true
		}
	} else {
		g.imports["github.com/mbriggs/grail/record"] = true
	}
	handle := db + ".DB"
	var args, params, dest string
	for _, p := range q.params {
		params += ", " + p.Name + " " + p.Type
		arg := p.Name
		if target == SQLite {
			arg = fmt.Sprintf("sql.Named(%q,%s)", p.Name, p.Name)
		}
		args += ", " + arg
	}
	var typ string
	switch len(q.columns) {
	case 0:
		handle = db + ".Execer"
	case 1:
		typ = q.columns[0].Type
		dest = "&result"
	default:
		typ = q.name + "Row"
		if err := g.declare(typ, "SQL query result"); err != nil {
			return err
		}
		fmt.Fprintf(b, "\ntype %s struct {\n", typ)
		for _, f := range q.columns {
			fmt.Fprintf(b, "%s %s\n", f.Name, f.Type)
			dest += ", &result." + f.Name
		}
		dest = strings.TrimPrefix(dest, ", ")
		b.WriteString("}\n")
	}
	returns := map[string]string{":exec": "error", ":execrows": "(int64,error)", ":one": "(" + typ + ",error)", ":many": "([]" + typ + ",error)"}
	fmt.Fprintf(b, "\nfunc %s(ctx context.Context, db %s%s) %s {\n const querySQL = %q\n", q.name, handle, params, returns[q.mode], q.sql)
	switch q.mode {
	case ":exec":
		fmt.Fprintf(b, "_,err:=db.%s(ctx,querySQL%s)\nreturn err\n", exec, args)
	case ":execrows":
		fmt.Fprintf(b, "result,err:=db.%s(ctx,querySQL%s)\nif err!=nil{return 0,err}\nreturn result.RowsAffected()", exec, args)
		if target == PostgreSQL {
			b.WriteString(",nil")
		}
	case ":one":
		fmt.Fprintf(b, "var result %s\n", typ)
		if target == SQLite {
			fmt.Fprintf(b, "err:=sqlite.ScanRow(ctx,db,querySQL,[]any{%s},%s)\n", strings.TrimPrefix(args, ", "), dest)
		} else {
			fmt.Fprintf(b, "err:=db.QueryRow(ctx,querySQL%s).Scan(%s)\n", args, dest)
		}
		b.WriteString("if err!=nil{var zero " + typ + ";return zero,err}\nreturn result,nil")
	case ":many":
		if target == SQLite {
			fmt.Fprintf(b, "return sqlite.Collect(ctx,db,querySQL,[]any{%s},func(row sqlite.Row)(%s,error){\n", strings.TrimPrefix(args, ", "), typ)
		} else {
			g.imports["github.com/jackc/pgx/v5"] = true
			fmt.Fprintf(b, "rows,err:=db.Query(ctx,querySQL%s)\nif err!=nil{return nil,err}\nreturn pgx.CollectRows(rows,func(row pgx.CollectableRow)(%s,error){\n", args, typ)
		}
		fmt.Fprintf(b, "var result %s\nerr:=row.Scan(%s)\nreturn result,err\n})", typ, dest)
	}
	b.WriteString("\n}\n")
	return nil
}
