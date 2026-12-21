package catalogsql_test

import (
	"github.com/mbriggs/grail/internal/sqlcore"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/catalogsql"
)

func TestConflictTargetRetainsPartialIndexPredicate(t *testing.T) {
	type row struct{}
	const target = `("email") WHERE "deleted_at" IS NULL`
	stmt := arel.Insert[row]("public", "users").Values(arel.Column[row, string]("email").Set("a@example.org"))
	sql, _, err := sqlcore.OnConflictSQL(stmt, arel.PostgreSQL, catalogsql.Trusted(target)).Build()
	if err != nil || !strings.Contains(sql, "ON CONFLICT "+target+" DO NOTHING") {
		t.Fatal(sql, err)
	}
	if _, _, err := sqlcore.OnConflictSQL(stmt, arel.PostgreSQL, catalogsql.Target{}).Build(); err == nil {
		t.Fatal("empty catalog target accepted")
	}
}
