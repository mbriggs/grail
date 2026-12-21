package recordgen

import (
	"fmt"
	"strings"
)

func (g *generator) emitQuery(target Target, q *namedQuery) error {
	b := &g.body
	g.imports["context"] = true
	g.imports["github.com/mbriggs/grail/record"] = true
	g.imports["github.com/mbriggs/grail/arel"] = true
	if target == SQLite && len(q.params) > 0 {
		g.imports["database/sql"] = true
	}
	args, params := g.arguments(q, target)
	typ, dest, err := g.queryResult(q)
	if err != nil {
		return err
	}
	if q.mode == ":each" {
		params += ", visit func(" + typ + ") error"
	}
	returns := map[string]string{":each": "error", ":exec": "error", ":execrows": "(int64,error)", ":one": "(" + typ + ",error)", ":many": "([]" + typ + ",error)"}
	fmt.Fprintf(b, "\nfunc %s(ctx context.Context, db record.DB%s) %s {\n const querySQL = %q\n", q.name, params, returns[q.mode], q.sql)
	g.queryBody(target, q, args, typ, dest)
	return nil
}
func (g *generator) arguments(q *namedQuery, target Target) (args, params string) {
	var bound []string
	for _, p := range q.params {
		params += ", " + p.Name + " " + p.Type
	}
	for _, b := range q.bindings {
		p := b.argument(q)
		arg := p.Name
		if target == SQLite {
			if strings.HasPrefix(p.Type, "[]") && p.Type != "[]byte" {
				g.imports["github.com/mbriggs/grail/record/sqlite"] = true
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
func (g *generator) queryResult(q *namedQuery) (typ, dest string, err error) {
	b := &g.body

	switch {
	case q.into != "":
		typ = q.into
		for _, f := range q.columns {
			dest += ", &result." + f.Name
		}
		dest = strings.TrimPrefix(dest, ", ")
	case len(q.columns) == 0:
		return "", "", nil
	case len(q.columns) == 1:
		typ = q.columns[0].Type
		dest = "&result"
	default:
		typ = q.name + "Row"
		if err := g.declareQuery(typ, "SQL query result"); err != nil {
			return "", "", err
		}
		fmt.Fprintf(b, "\ntype %s struct {\n", typ)
		for _, f := range q.columns {
			fmt.Fprintf(b, "%s %s\n", f.Name, f.Type)
			dest += ", &result." + f.Name
		}
		dest = strings.TrimPrefix(dest, ", ")
		b.WriteString("}\n")
	}
	return typ, dest, nil
}
func (g *generator) queryBody(target Target, q *namedQuery, args, typ, dest string) {
	b := &g.body
	snapshot := ""
	if q.snapshot {
		snapshot = "snapshot" + typ + "(&result)\n"
	}
	dialect := "arel.PostgreSQL"
	if target == SQLite {
		dialect = "arel.SQLite"
	}
	mismatch := map[string]string{":one": "var zero " + typ + ";return zero,", ":many": "return nil,", ":each": "return ", ":execrows": "return 0,", ":exec": "return "}
	fmt.Fprintf(b, "if db.Dialect()!=%s{%srecord.ErrDialectMismatch}\n", dialect, mismatch[q.mode])
	switch q.mode {
	case ":exec":
		fmt.Fprintf(b, "_,err:=db.Exec(ctx,querySQL%s)\nreturn err", args)
	case ":execrows":
		fmt.Fprintf(b, "return db.Exec(ctx,querySQL%s)", args)
	case ":one":
		fmt.Fprintf(b, "var result %s\n", typ)
		fmt.Fprintf(b, "err:=record.ScanRow(ctx,db,querySQL,[]any{%s},%s)\n", strings.TrimPrefix(args, ", "), dest)
		b.WriteString("if err!=nil{var zero " + typ + ";return zero,err}\n" + snapshot + "return result,nil")
	case ":each":
		fmt.Fprintf(b, `return record.VisitRows(ctx,db,querySQL,[]any{%s},func(row record.Scanner)error{
 var result %s
 if err:=row.Scan(%s);err!=nil{return err}
 %s
 return visit(result)
 })`, strings.TrimPrefix(args, ", "), typ, dest, snapshot)
	case ":many":
		fmt.Fprintf(b, "return record.Collect(ctx,db,querySQL,[]any{%s},func(row record.Scanner)(%s,error){\n", strings.TrimPrefix(args, ", "), typ)
		fmt.Fprintf(b, "var result %s\nerr:=row.Scan(%s)\n", typ, dest)
		if snapshot != "" {
			b.WriteString("if err==nil{" + snapshot + "}\n")
		}
		b.WriteString("return result,err\n})")
	}
	b.WriteString("\n}\n")
}
