package sqlite

import (
	"slices"
	"testing"
)

func TestIndexTerms(t *testing.T) {
	for _, tc := range []struct {
		ddl       string
		keys      []string
		predicate string
	}{
		{`CREATE UNIQUE INDEX "idx""(" ON [test)] ("Key", lower(replace([value,], 'it''s )', ',')) COLLATE NOCASE DESC) WHERE ("Key" > 5)`, []string{`"Key"`, `lower(replace([value,], 'it''s )', ',')) COLLATE NOCASE DESC`}, `("Key" > 5)`},
		{"CREATE UNIQUE INDEX a ON b /* ( */ (`a,b`,-- ) ,\n c) whERe (a='--') -- tail", []string{"`a,b`", "c"}, "(a='--')"},
		{`CREATE INDEX x ON y(lower('a;/*'), [z]) WHERE z='where' AND length(name)>0;`, []string{"lower('a;/*')", "[z]"}, "z='where' AND length(name)>0"},
	} {
		keys, predicate := indexTerms(tc.ddl)
		if !slices.Equal(keys, tc.keys) || predicate != tc.predicate {
			t.Fatal(keys, predicate)
		}
	}
	for _, ddl := range []string{"", "()", "(id,)", "(a; b)", "(x) WHERE (", "(a,b) DROP", "(a); SELECT 1", "(id /*", "(id,'x)", "(a))", "(a,[b)"} {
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
	})
}
