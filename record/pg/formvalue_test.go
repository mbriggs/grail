package pg_test

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/formvalue"
)

func TestFormValueCodecs(t *testing.T) {
	uuid := reflect.TypeFor[pgtype.UUID]()
	if !formvalue.Accepts("uuid", uuid) || formvalue.Accepts("decimal", uuid) {
		t.Fatal("UUID must accept only the UUID control")
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[pgtype.Numeric](), reflect.TypeFor[*pgtype.Numeric]()} {
		if !formvalue.Accepts("decimal", typ) {
			t.Fatal("rejected", typ)
		}
		amount := reflect.New(typ).Elem()
		if formvalue.Text(amount) != "" || !formvalue.Set(amount, "decimal", "-00.9000") || formvalue.Text(amount) != "-0.9" {
			t.Fatal(typ, amount)
		}
		if formvalue.Set(amount, "decimal", "1e42") || formvalue.Text(amount) != "-0.9" {
			t.Fatal("failed assignment changed the previous amount", typ)
		}
		// Editing a form must never mutate the original row's coefficient.
		draft := reflect.New(typ).Elem()
		if !formvalue.Copy(draft, amount, formvalue.Text(amount)) {
			t.Fatal("copy failed", typ)
		}
		reflect.Indirect(draft).Interface().(pgtype.Numeric).Int.SetInt64(0)
		if formvalue.Text(amount) != "-0.9" {
			t.Fatal("draft aliases the original amount", typ)
		}
		if typ.Kind() == reflect.Pointer && (!formvalue.Set(amount, "decimal", "") || !amount.IsNil()) {
			t.Fatal("did not clear", typ)
		}
	}
}
