package sqlite

import (
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/schema"
)

func TestIndexTargetMismatch(t *testing.T) {
	for ddl, partial := range map[string]bool{
		"CREATE UNIQUE INDEX idx ON items(a, b) WHERE a > 0": true,  // extra key
		"CREATE UNIQUE INDEX idx ON items(a) WHERE a > 0":    false, // unexpected predicate
	} {
		idx := schema.Index{
			Definition: ddl, Unique: true, Partial: partial,
			Columns: []string{"a"}, Collations: []string{"BINARY"}, Keys: []string{"a"},
		}
		indexTarget(&idx)
		if idx.Predicate != "" || idx.ConflictTarget != "" || !slices.Equal(idx.Keys, idx.Columns) {
			t.Errorf("inconsistent index published parsed metadata: %+v", idx)
		}
	}
}

func TestIndexTerms(t *testing.T) {
	for _, tc := range []struct {
		ddl       string
		predicate string
		keys      []string
	}{
		{ddl: `CREATE UNIQUE INDEX "idx""(" ON [test)] ("Key", lower(replace([value,], 'it''s )', ',')) COLLATE NOCASE DESC) WHERE ("Key" > 5)`, keys: []string{`"Key"`, `lower(replace([value,], 'it''s )', ',')) COLLATE NOCASE DESC`}, predicate: `("Key" > 5)`},
		{ddl: "CREATE UNIQUE INDEX a ON b /* ( */ (`a,b`,-- ) ,\n c) whERe (a='--') -- tail", keys: []string{"`a,b`", "c"}, predicate: "(a='--')"},
		{ddl: `CREATE INDEX x ON y(lower('a;/*'), [z]) WHERE z='where' AND length(name)>0;`, keys: []string{"lower('a;/*')", "[z]"}, predicate: "z='where' AND length(name)>0"},
		{ddl: "CREATE INDEX a ON b ((c+d), e) WHERE/* guard */(f); /* end */ -- note", keys: []string{"(c+d)", "e"}, predicate: "(f)"},
		{ddl: "(x) WHERE \u2003id\u00a0;--trail", keys: []string{"x"}, predicate: "\u2003id\u00a0"},
	} {
		keys, predicate := indexTerms(tc.ddl)
		if !slices.Equal(keys, tc.keys) || predicate != tc.predicate {
			t.Fatal(keys, predicate)
		}
	}
	for _, ddl := range []string{"", "()", "(id,)", "(a; b)", "(x) WHERE (", "(a,b) DROP", "(a); SELECT 1", "(id /*", "(id,'x)", "(a))", "(a,[b)", "(x) wherefoo", "(x) WHERE$col", "(x) WHERE\u00a0col", "(x) WHERE/**/", "(x);--a\nSELECT 1", "(x); /*", "(x) WHERE x=(;"} {
		if keys, _ := indexTerms(ddl); keys != nil {
			t.Error(ddl, keys)
		}
	}
}

func FuzzIndexTerms(f *testing.F) {
	for _, s := range []string{"CREATE INDEX idx ON x(lower(x)) WHERE x > 2", "(a,'(')", "(x) WHERE a=';'", "(--\n)", "([id], /*))*/ b)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, ddl string) {
		terms, _ := indexTerms(ddl)
		if slices.Contains(terms, "") {
			t.Fatal(terms)
		}
		// A literal may contain any of the list or comment delimiters. Vary
		// both a key and the predicate, and compare with the original bytes.
		literal := "'" + strings.ReplaceAll(ddl, "'", "''") + "'"
		expr := "coalesce(name," + literal + ")"
		pred := "name != " + literal
		keys, got := indexTerms("CREATE INDEX i ON t(" + expr + ",/* ,) */id) WHERE " + pred + "; -- tail")
		if !slices.Equal(keys, []string{expr, "id"}) || got != pred {
			t.Fatalf("changed key or predicate: %q %q", keys, got)
		}
	})
}
