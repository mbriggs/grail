package domain

import (
	"encoding/json/v2"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/arel"
)

var stages = map[string]int64{"packed": 10, "shipped": 30}
var carriers = map[string]string{"postal": "P", "courier": "C"}

// Validate both labels before changing either column.
func (o *Order) setShipping(stage, carrier string) bool {
	s, validStage := stages[stage]
	c, validCarrier := carriers[carrier]
	if !validStage || !validCarrier {
		return false
	}
	o.Stage, o.Carrier = &s, &c
	return true
}

func label[V comparable](labels map[string]V, stored *V) string {
	if stored != nil {
		for name, value := range labels {
			if value == *stored {
				return name
			}
		}
	}
	return ""
}

func TestOrderStates(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	o := Orders.New()
	o.Number = "A"
	trace := []any{label(stages, o.Stage), label(carriers, o.Carrier)}
	save := func(o Order) Order {
		t.Helper()
		saved, err := Orders.Save(ctx, db, o)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Orders.Find(ctx, db, saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		trace = append(trace, got.Stage, got.Carrier)
		return got
	}
	o = save(o)
	if o.setShipping("unknown", "courier") || o.setShipping("shipped", "unknown") ||
		*o.Stage != 10 || *o.Carrier != "P" {
		t.Fatal("invalid shipping change")
	}
	if !o.setShipping("shipped", "courier") {
		t.Fatal("valid shipping change")
	}
	save(o)
	empty, err := Orders.Create(ctx, db, Orders.Number.Set("B"), Orders.Stage.Null(), Orders.Carrier.Null())
	if err != nil || empty.Stage != nil || empty.Carrier != nil {
		t.Fatal("explicit null", err)
	}
	// A newer deployment can write codes unknown to this application.
	future, err := Orders.Create(ctx, db, Orders.Number.Set("C"), Orders.Stage.Set(90), Orders.Carrier.Set("X"))
	if err != nil || label(stages, future.Stage) != "" || label(carriers, future.Carrier) != "" {
		t.Fatal("unknown labels", err)
	}
	future.Number = "C2"
	save(future)

	match := func(predicates ...arel.Predicate[*Order]) {
		t.Helper()
		rows, err := Orders.Where(predicates...).Order(Orders.Number.Asc()).All(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		var numbers []string
		for _, row := range rows {
			numbers = append(numbers, row.Number)
		}
		trace = append(trace, numbers)
	}
	s, c := arel.ColumnOf(Orders.Stage), arel.ColumnOf(Orders.Carrier)
	match(s.Eq(stages["shipped"]), c.Eq(carriers["courier"]))
	match(s.IsDistinctFrom(stages["shipped"]), c.IsDistinctFrom(carriers["courier"]))
	match(s.IsNull(), c.IsNull())
	match(s.Ne(stages["shipped"]), c.Ne(carriers["courier"]))
	out, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("order states", string(out))
}
