package formvalue

import (
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestTextCodec(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[string](), reflect.TypeFor[*string](), reflect.TypeFor[pgtype.Numeric](), reflect.TypeFor[*pgtype.Numeric](), reflect.TypeFor[sql.NullString]()} {
		if !Accepts("decimal", typ) {
			t.Errorf("rejected %v", typ)
			continue
		}
		value := reflect.New(typ).Elem()
		if Text(value) != "" || !Set(value, "decimal", "-00.9000") || Text(value) != "-0.9" {
			t.Fatal(typ, value)
		}
		if Set(value, "decimal", "1e42") || Text(value) != "-0.9" {
			t.Fatal("failed assignment changed the previous amount", typ)
		}
		if typ.Kind() == reflect.Pointer && (!Set(value, "decimal", "") || !value.IsNil()) {
			t.Fatal("did not clear", typ)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[int](), reflect.TypeFor[time.Time](), reflect.TypeFor[**string](), reflect.TypeFor[pgtype.UUID](), reflect.TypeFor[sql.NullInt64]()} {
		if Accepts("decimal", typ) {
			t.Fatal(typ)
		}
	}
	if Accepts("unexpected", reflect.TypeFor[string]()) {
		t.Fatal("unknown format")
	}
}
