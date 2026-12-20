package sqlite_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

func TestJSONArgument(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	keys := []int64{9007199254740993, 2, 2}
	arg := sqlite.JSON(keys)
	keys[0] = 3
	for _, test := range []struct {
		arg  any
		want string
	}{
		{arg, "[9007199254740993,2,2]"},
		{sqlite.JSON([]int64(nil)), "[]"},
		{sqlite.JSON([]string{"a\"b", "🦊"}), `["a\"b","🦊"]`},
	} {
		var typ, got string
		err := db.QueryRowContext(ctx, "SELECT typeof(?1), (SELECT json_group_array(value) FROM json_each(?1))", test.arg).Scan(&typ, &got)
		if err != nil || typ != "text" || got != test.want {
			t.Fatalf("got %s %q, want text %q: %v", typ, got, test.want, err)
		}
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE selected(id INTEGER PRIMARY KEY); INSERT INTO selected VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	// A failed encoding must never turn an exclusion into an empty list.
	_, err := db.ExecContext(ctx, "DELETE FROM selected WHERE id NOT IN (SELECT value FROM json_each(?))", sqlite.JSON([]string{"\xff"}))
	var encoding *jsontext.SyntacticError
	if !errors.As(err, &encoding) {
		t.Fatalf("missing JSON error: %v", err)
	}
	var id int
	if err := db.QueryRowContext(ctx, "SELECT id FROM selected").Scan(&id); err != nil || id != 1 {
		t.Fatal(id, err)
	}
}

func BenchmarkJSONArgument(b *testing.B) {
	db := open(b)
	ctx := b.Context()
	for _, input := range []struct {
		ids  any
		name string
		ok   bool
	}{
		{name: "room", ids: []int64{1, 3, 5, 7}, ok: true},
		{name: "invalid", ids: []string{"\xff"}, ok: false},
	} {
		for _, bind := range []bool{false, true} {
			name := input.name + "/manual"
			if bind {
				name = input.name + "/bind"
			}
			b.Run(name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					var arg any
					var err error
					if bind {
						arg = sqlite.JSON(input.ids)
					} else {
						var data []byte
						data, err = json.Marshal(input.ids)
						arg = string(data)
					}
					if err == nil {
						var n int
						err = db.QueryRowContext(ctx, "SELECT count(*) FROM json_each(?)", arg).Scan(&n)
					}
					if (err == nil) != input.ok {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
