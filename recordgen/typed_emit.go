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
	args, params := q.arguments(target)
	handle, typ, dest, err := g.queryResult(q, db)
	if err != nil {
		return err
	}
	if q.mode == ":each" {
		params += ", visit func(" + typ + ") error"
	}
	returns := map[string]string{":each": "error", ":exec": "error", ":execrows": "(int64,error)", ":one": "(" + typ + ",error)", ":many": "([]" + typ + ",error)"}
	fmt.Fprintf(b, "\nfunc %s(ctx context.Context, db %s%s) %s {\n const querySQL = %q\n", q.name, handle, params, returns[q.mode], q.sql)
	g.queryBody(target, q, exec, args, typ, dest)
	return nil
}
func (q *namedQuery) arguments(target Target) (args, params string) {
	var bound []string
	for _, p := range q.params {
		params += ", " + p.Name + " " + p.Type
	}
	for _, b := range q.bindings {
		p := b.argument(q)
		arg := p.Name
		if target == SQLite {
			if strings.HasPrefix(p.Type, "[]") && p.Type != "[]byte" {
				arg = "sqlite.JSON(" + arg + ")"
			}
			arg = fmt.Sprintf("sql.Named(%q,%s)", b.name, arg)
		}
		bound = append(bound, arg)
	}
	if len(bound) != 0 {
		args = ", " + strings.Join(bound, ", ")
	}
	return args, params
}
func (g *generator) queryResult(q *namedQuery, db string) (handle, typ, dest string, err error) {
	b := &g.body
	handle = db + ".DB"
	switch {
	case q.into != "":
		typ = q.into
		for _, f := range q.columns {
			dest += ", &result." + f.Name
		}
		dest = strings.TrimPrefix(dest, ", ")
	case len(q.columns) == 0:
		handle = db + ".Execer"
	case len(q.columns) == 1:
		typ = q.columns[0].Type
		dest = "&result"
	default:
		typ = q.name + "Row"
		if err := g.declareQuery(typ, "SQL query result"); err != nil {
			return "", "", "", err
		}
		fmt.Fprintf(b, "\ntype %s struct {\n", typ)
		for _, f := range q.columns {
			fmt.Fprintf(b, "%s %s\n", f.Name, f.Type)
			dest += ", &result." + f.Name
		}
		dest = strings.TrimPrefix(dest, ", ")
		b.WriteString("}\n")
	}
	return handle, typ, dest, nil
}
func (g *generator) queryBody(target Target, q *namedQuery, exec, args, typ, dest string) {
	b := &g.body
	snapshot := ""
	if q.snapshot {
		snapshot = "snapshot" + typ + "(&result)\n"
	}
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
		b.WriteString("if err!=nil{var zero " + typ + ";return zero,err}\n" + snapshot + "return result,nil")
	case ":each":
		if target == SQLite {
			fmt.Fprintf(b, `return sqlite.VisitRows(ctx,db,querySQL,[]any{%s},func(row sqlite.Row)error{
 var result %s
 if err:=row.Scan(%s);err!=nil{return err}
 %s
 return visit(result)
 })`, strings.TrimPrefix(args, ", "), typ, dest, snapshot)
			break
		}
		fmt.Fprintf(b, `rows,err:=db.Query(ctx,querySQL%s)
 if err!=nil{return err}
 defer rows.Close()
 for rows.Next(){
 var result %s
 if err:=rows.Scan(%s);err!=nil{return err}
 %s
 if err:=visit(result);err!=nil{return err}
 }
 return rows.Err()`, args, typ, dest, snapshot)
	case ":many":
		if target == SQLite {
			fmt.Fprintf(b, "return sqlite.Collect(ctx,db,querySQL,[]any{%s},func(row sqlite.Row)(%s,error){\n", strings.TrimPrefix(args, ", "), typ)
		} else {
			g.imports["github.com/jackc/pgx/v5"] = true
			fmt.Fprintf(b, "rows,err:=db.Query(ctx,querySQL%s)\nif err!=nil{return nil,err}\nreturn pgx.CollectRows(rows,func(row pgx.CollectableRow)(%s,error){\n", args, typ)
		}
		fmt.Fprintf(b, "var result %s\nerr:=row.Scan(%s)\n", typ, dest)
		if snapshot != "" {
			b.WriteString("if err==nil{" + snapshot + "}\n")
		}
		b.WriteString("return result,err\n})")
	}
	b.WriteString("\n}\n")
}
