package models

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
)

type ruleInput map[string]json.RawMessage

// The oracle uses literal JSON tokens and comparable SQL values. It never
// calls the decoder, compares pointers or inspects the generated SQL.
type ruleState struct {
	units   sql.NullInt64
	enabled bool
}

func (r ruleState) apply(count, flag string) ruleState {
	switch count {
	case "null":
		r.units = sql.NullInt64{}
	case "0":
		r.units = sql.NullInt64{Valid: true}
	case "7":
		r.units = sql.NullInt64{Int64: 7, Valid: true}
	}
	if flag != "" {
		r.enabled = flag == "true"
	}
	return r
}

func (r ruleState) matches(row RestockRule) bool {
	return r.enabled == row.Enabled && r.units.Valid == (row.Units != nil) && (!r.units.Valid || r.units.Int64 == *row.Units)
}

func testRuleDefaultHistories(t *testing.T, db indexDB) {
	ctx, rules := t.Context(), RestockRules
	fields := params.Permit(rules.Units, rules.Enabled)
	// The computed default has no draft value. Only a submitted key
	// distinguishes explicit NULL from an omitted threshold on insert.
	apply := func(row RestockRule, in ruleInput) (RestockRule, error) {
		if len(in) == 0 {
			return row, nil // This operation permits an empty create or patch.
		}
		return fields.ApplyJSON(row, in)
	}
	createRule := func(db indexDB, in ruleInput) (RestockRule, error) {
		row, err := apply(rules.New(), in)
		if err != nil {
			return RestockRule{}, err
		}
		var attrs record.Row[RestockRule]
		if _, ok := in["units"]; ok {
			attrs = append(attrs, rules.Units.SetPtr(row.Units))
		}
		if _, ok := in["enabled"]; ok {
			attrs = append(attrs, rules.Enabled.Set(row.Enabled))
		}
		return rules.Create(ctx, db, attrs...)
	}
	editRule := func(db indexDB, old RestockRule, in ruleInput) (RestockRule, error) {
		row, err := apply(old, in)
		if err != nil {
			return RestockRule{}, err
		}
		return rules.Save(ctx, db, row)
	}
	initial, err := createRule(db, nil)
	if err != nil || initial.Units == nil || *initial.Units != 7 || rules.New().Units != nil {
		t.Fatal("computed threshold", initial, err)
	}
	for _, invalid := range []ruleInput{
		{"units": []byte(`"bad"`), "enabled": []byte("false")},
		{"units": []byte("0"), "enabled": []byte("null")},
	} {
		_, createErr := createRule(nil, invalid)
		_, editErr := editRule(nil, initial, invalid)
		for _, err := range []error{createErr, editErr} {
			var issues model.Errors[RestockRule]
			if !errors.As(err, &issues) || issues.Len() != 1 {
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
			in := ruleInput{}
			if count != "" {
				in["units"] = []byte(count)
			}
			if flag != "" {
				in["enabled"] = []byte(flag)
			}
			inputs = append(inputs, testInput{count, flag, in})
		}
	}
	if len(inputs) != 12 {
		t.Fatal("incomplete rule inputs", len(inputs))
	}
	defaults := ruleState{sql.NullInt64{Int64: 7, Valid: true}, true}
	for _, create := range inputs {
		for _, edit := range inputs {
			t.Run(create.count+"-"+create.flag+"/"+edit.count+"-"+edit.flag, func(t *testing.T) {
				before := defaults.apply(create.count, create.flag)
				row, err := createRule(db, create.in)
				if err != nil || row.ID <= 0 || row.LockVersion != 0 || !before.matches(row) {
					t.Fatal("insert", row, err)
				}
				after := before.apply(edit.count, edit.flag)
				version := int64(0)
				if after != before {
					version++
				}
				saved, err := editRule(db, row, edit.in)
				if err != nil || saved.ID != row.ID || saved.LockVersion != version || !after.matches(saved) || !before.matches(row) || row.LockVersion != 0 {
					t.Fatal("edit", row, saved, err)
				}
				if version != 0 {
					if _, err := editRule(db, row, nil); !errors.Is(err, record.ErrStale) {
						t.Fatal("stale empty edit", err)
					}
				}
				read, err := rules.Find(ctx, db, row.ID)
				if err != nil || !reflect.DeepEqual(read, saved) {
					t.Fatal("reload", read, saved, err)
				}
			})
		}
	}
}
