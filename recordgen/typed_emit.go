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
	args, params := q.arguments(target)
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
				arg = "record.JSON(" + arg + ")"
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
		dest = "result"
	default:
		typ = q.name + "Row"
		if err := g.declareQuery(typ, "the result of "+q.origin); err != nil {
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
	dialect := "arel.PostgreSQL"
	if target == SQLite {
		dialect = "arel.SQLite"
	}
	if q.mode == ":exec" || q.mode == ":execrows" {
		method := "Exec"
		if q.mode == ":execrows" {
			method = "ExecRows"
		}
		fmt.Fprintf(b, "return record.Command{Dialect:%s,SQL:querySQL}.%s(ctx,db%s)\n}\n", dialect, method, args)
		return
	}
	method := map[string]string{":one": "One", ":many": "Many", ":each": "Each"}[q.mode]
	if q.mode == ":each" {
		args = ",visit" + args
	}
	fmt.Fprintf(b, "return record.Query[%s]{Dialect:%s,SQL:querySQL,Dest:func(result *%s)[]any{return []any{%s}},", typ, dialect, typ, dest)
	if q.snapshot {
		fmt.Fprintf(b, "Snapshot:snapshot%s,", typ)
	}
	fmt.Fprintf(b, "}.%s(ctx,db%s)\n}\n", method, args)
}
