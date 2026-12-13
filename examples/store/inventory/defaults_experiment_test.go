package inventory

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"grail/arel"
	"grail/internal/testdb"
	"grail/model"
	"grail/record"
	"grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// A test-only Stockroom restock rule. Omission on insert chooses the
// database threshold, explicit NULL disables it and zero means empty stock.
type restockRule struct {
	ID      int64
	Units   *int32
	Enabled bool
	Version int64 `db:"lock_version"`
}

type ruleInput struct {
	units   supplied[int32]
	enabled supplied[bool]
}

var units = arel.Column[restockRule, int32]("units")
var enabled = arel.Column[restockRule, bool]("enabled")

// Nullable fields admit explicit null. Keep a fresh pointer
// so later mutations to the input cannot change a prepared assignment.
func optional[T, V any](issues *model.Errors[T], field model.TypedField[T, V], dst **V, in supplied[V]) {
	switch in.state {
	case absent:
	case null:
		*dst = nil
	case present:
		*dst = &in.value
	default:
		issues.AddCode(field, "cast", "Invalid value.")
	}
}

func (in ruleInput) fields(old *restockRule) ([]record.Assignment[restockRule], error) {
	var issues model.Errors[restockRule]
	var next restockRule
	if old != nil {
		next = *old
	}
	optional(&issues, units, &next.Units, in.units)
	next.Enabled = checkField(&issues, enabled, next.Enabled, in.enabled).value
	if err := issues.Err(); err != nil {
		return nil, err
	}
	if old != nil {
		var changes record.Changes[restockRule]
		record.SetNullable(&changes, units, old.Units, next.Units)
		record.Set(&changes, enabled, old.Enabled, next.Enabled)
		return changes.Assignments(), nil
	}
	var fields []record.Assignment[restockRule]
	if in.units.state != absent {
		fields = append(fields, units.SetPtr(next.Units))
	}
	if in.enabled.state != absent {
		fields = append(fields, enabled.Set(next.Enabled))
	}
	return fields, nil
}

func saveRule[D any](ctx context.Context, db D, store record.StoreFor[restockRule, D], old *restockRule, in ruleInput) (restockRule, error) {
	fields, err := in.fields(old)
	if err != nil {
		return restockRule{}, err
	}
	if old == nil {
		return store.Create(ctx, db, fields...)
	}
	return store.Update(ctx, db, []any{old.ID, old.Version}, fields...)
}

func TestRuleDefaultHistories(t *testing.T) {
	const columns = ", units integer DEFAULT 7, enabled boolean NOT NULL DEFAULT TRUE, lock_version bigint NOT NULL)"
	keys, writable := []string{"id"}, []string{"units", "enabled"}
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), "CREATE TABLE rules(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY"+columns); err != nil {
			t.Fatal(err)
		}
		store := record.NewStore[restockRule]("", "rules", keys, writable, nil).WithLockVersion()
		ruleHistories[record.DB](t, db, store)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE rules(id integer PRIMARY KEY"+columns); err != nil {
			t.Fatal(err)
		}
		q := sqlite.From("", "rules", []string{"id", "units", "enabled", "lock_version"}, func(r *restockRule) []any { return []any{&r.ID, &r.Units, &r.Enabled, &r.Version} })
		store := sqlite.NewStore("", "rules", keys, writable, nil, q).WithLockVersion()
		ruleHistories[sqlite.DB](t, db, store)
	})
}

// The oracle uses literal JSON tokens and comparable SQL values. It never
// calls the decoder, compares pointers or inspects the generated SQL.
type ruleState struct {
	units   sql.NullInt32
	enabled bool
}

func (r ruleState) apply(count, flag string) ruleState {
	switch count {
	case "null":
		r.units = sql.NullInt32{}
	case "0":
		r.units = sql.NullInt32{Valid: true}
	case "7":
		r.units = sql.NullInt32{Int32: 7, Valid: true}
	}
	if flag != "" {
		r.enabled = flag == "true"
	}
	return r
}

func (r ruleState) matches(row restockRule) bool {
	return r.enabled == row.Enabled && r.units.Valid == (row.Units != nil) && (!r.units.Valid || r.units.Int32 == *row.Units)
}

func ruleHistories[D any](t *testing.T, db D, store record.StoreFor[restockRule, D]) {
	ctx := t.Context()
	for _, invalid := range []ruleInput{
		{units: jsonField[int32]([]byte(`"bad"`)), enabled: provide(false)},
		{units: provide(int32(0)), enabled: jsonField[bool]([]byte("null"))},
	} {
		var disconnected D
		for _, base := range []*restockRule{nil, {ID: 1}} {
			var issues model.Errors[restockRule]
			if _, err := saveRule(ctx, disconnected, store, base, invalid); !errors.As(err, &issues) || issues.Len() != 1 {
				t.Fatalf("invalid proposal reached write path: %v", err)
			}
		}
	}
	type testInput struct {
		count, flag string
		in          ruleInput
	}
	var inputs []testInput
	for _, count := range []string{"", "null", "0", "7"} {
		for _, flag := range []string{"", "false", "true"} {
			var in ruleInput
			if count != "" {
				in.units = jsonField[int32]([]byte(count))
			}
			if flag != "" {
				in.enabled = jsonField[bool]([]byte(flag))
			}
			inputs = append(inputs, testInput{count, flag, in})
		}
	}
	defaults := ruleState{sql.NullInt32{Int32: 7, Valid: true}, true}
	for _, create := range inputs {
		for _, edit := range inputs {
			t.Run(create.count+"-"+create.flag+"/"+edit.count+"-"+edit.flag, func(t *testing.T) {
				before := defaults.apply(create.count, create.flag)
				row, err := saveRule(ctx, db, store, nil, create.in)
				if err != nil || row.ID <= 0 || row.Version != 0 || !before.matches(row) {
					t.Fatal("insert", row, err)
				}
				after := before.apply(edit.count, edit.flag)
				version := int64(0)
				if after != before {
					version++
				}
				saved, err := saveRule(ctx, db, store, &row, edit.in)
				if err != nil || saved.ID != row.ID || saved.Version != version || !after.matches(saved) || !before.matches(row) || row.Version != 0 {
					t.Fatal("edit", row, saved, err)
				}
				if version != 0 {
					if _, err := saveRule(ctx, db, store, &row, ruleInput{}); !errors.Is(err, record.ErrStale) {
						t.Fatal("stale empty edit", err)
					}
				}
				read, err := store.Find(ctx, db, row.ID)
				if err != nil || !reflect.DeepEqual(read, saved) {
					t.Fatal("reload", read, saved, err)
				}
			})
		}
	}
}
