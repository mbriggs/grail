package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/schema"
)

// The shared draft baseline is private. New builds independent nullable
// values, so even in-place edits cannot change another draft's defaults.
func (g *generator) save(t schema.Table, model string, policy writePolicy) {
	g.imports["errors"] = true
	fmt.Fprintf(&g.body, `
var draft%[1]s = defaults%[1]s()
func (ops%[1]s) New() %[1]s {
 row:=defaults%[1]s()
 row.revision=&draft%[1]s
 return row
}

func (ops%[1]s) IsNew(row %[1]s) bool {return row.revision==&draft%[1]s}
func (ops%[1]s) IsPersisted(row %[1]s) bool {return row.revision!=nil && row.revision!=&draft%[1]s}

// Changes reports edits to writable fields since New or the last full read.
// Untracked values have no baseline and Save rejects them.
func (table ops%[1]s) Changes(row %[1]s) record.Diff[%[1]s] {
 if row.revision==nil {return record.Diff[%[1]s]{}}
 before:=row.revision
`, model)
	// Ignore edits that Save cannot submit. Diff only retains column names.
	for _, c := range t.Columns {
		if !slices.Contains(policy.writable, c.Name) {
			fmt.Fprintf(&g.body, "row.%[1]s=before.%[1]s\n", GoName(c.Name))
		} else if slices.Contains(t.PrimaryKey, c.Name) {
			fmt.Fprintf(&g.body, "if row.revision!=&draft%[1]s {row.%[2]s=before.%[2]s}\n", model, GoName(c.Name))
		}
	}
	fmt.Fprintf(&g.body, `return table.Diff(before,&row)
}

func (table ops%[1]s) Save(ctx context.Context, db record.DB, row %[1]s) (%[1]s,error) {
 keys,fields,err:=table.writePlan(row,true)
 if err!=nil{return %[1]s{},err}
 if keys==nil{return table.Create(ctx,db,fields...)}
 return store%[1]s.Update(ctx,db,keys,fields...)
}

func (ops%[1]s) writePlan(row %[1]s, collect bool)([]any,record.Row[%[1]s],error){
 before:=row.revision
 if before==nil {return nil,nil,errors.New("cannot save untracked %[1]s: use New or load a full record")}
 insert:=before==&draft%[1]s
 var fields record.Row[%[1]s]
 if collect {
`, model)

	g.writeChanges(t, policy)
	g.refuseMovedKey(t, policy, model)
	fmt.Fprintln(&g.body, "}; if insert{return nil,fields,nil}")
	var args []string
	for _, name := range t.PrimaryKey {
		value := "before." + GoName(name)
		if policy.columns[name].Nullable {
			fmt.Fprintf(&g.body, "if %s==nil{return nil,nil,errors.New(%q)}\n", value, "cannot save "+model+" with a NULL primary key")
			if g.pointerField(policy.columns[name]) {
				value = "*" + value
			}
		}
		args = append(args, g.canonicalKey(policy.columns[name], value))
	}
	if policy.versionType != "" {
		args = append(args, "before.LockVersion")
	}
	fmt.Fprintf(&g.body, "return []any{%s},fields,nil\n}\n", strings.Join(args, ","))
}

// An edited key can't move the row, and Save would otherwise report success for an edit
// that it left out. The database computes a generated key, so like any computed column its
// field is only for reading.
func (g *generator) refuseMovedKey(t schema.Table, policy writePolicy, model string) {
	var keys []schema.Column
	for _, name := range t.PrimaryKey {
		if c := policy.columns[name]; c.Generated == "" {
			keys = append(keys, c)
		}
	}
	if len(keys) == 0 {
		return
	}
	fmt.Fprintf(&g.body, "if !insert {\nvar moved record.Row[%s]\n", model)
	for _, c := range keys {
		method, required := "AppendChange", ",false"
		if g.pointerField(c) {
			method, required = "AppendNullableChange", ""
		}
		fmt.Fprintf(&g.body, "record.%s(&moved,%s,before.%s,row.%s%s%s)\n", method, g.comparisonField(RelationName(t.Name), c), GoName(c.Name), GoName(c.Name), required, g.comparisonOption(c))
	}
	fmt.Fprintf(&g.body, "if len(moved)>0 {return nil,nil,errors.New(%q)}\n}\n", "cannot save "+model+" with an edited primary key: create a new row, or load the one you meant")
}

func (g *generator) writeChanges(t schema.Table, policy writePolicy) {
	for _, name := range policy.writable {
		c := policy.columns[name]
		key := slices.Contains(t.PrimaryKey, name)
		if key {
			fmt.Fprintln(&g.body, "if insert {")
		}
		method, required := "AppendChange", ",false"
		if g.pointerField(c) {
			method, required = "AppendNullableChange", ""
		} else if !c.Nullable && !hasValueDefault(c) && c.Identity == "" && c.Sequence == "" && !slices.Contains(policy.stamps, name) {
			required = ",insert"
		}
		fmt.Fprintf(&g.body, "record.%s(&fields,%s,before.%s,row.%s%s%s)\n", method, g.comparisonField(RelationName(t.Name), c), GoName(name), GoName(name), required, g.comparisonOption(c))
		if key {
			fmt.Fprintln(&g.body, "}")
		}
	}

}
