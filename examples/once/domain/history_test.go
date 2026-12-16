package domain

import (
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/testdb"
)

func TestPermalinkPlan(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+around, 1, 1, 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	got := plan.String()
	if !strings.Contains(got, "SEARCH m USING INTEGER PRIMARY KEY") ||
		strings.Count(got, "messages_room (room_id=? AND created_at") != 2 {
		t.Fatalf("want two time ranges and primary key lookups:\n%s", got)
	}
}
