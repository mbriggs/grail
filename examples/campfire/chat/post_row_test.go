package chat

import (
	"bytes"
	"reflect"
	"testing"
)

// A field the query loads but post forgets would be blank on the page.
func TestPostRowCopiesSharedFields(t *testing.T) {
	t.Parallel()
	row := postRow{Secret: bytes.Repeat([]byte{1}, 32)}
	from := reflect.ValueOf(&row).Elem()
	var shared []string
	for i := range from.NumField() {
		name, field := from.Type().Field(i).Name, from.Field(i)
		if to, ok := reflect.TypeFor[Post]().FieldByName(name); !ok || to.Type != field.Type() {
			continue // Body is rendered later. The rest never leave the row.
		}
		shared = append(shared, name)
		switch value := field.Addr().Interface().(type) {
		case *string:
			*value = name
		case *int64:
			*value = int64(i + 1)
		case *float64:
			*value = float64(i + 1)
		case *bool:
			*value = true
		default:
			t.Fatalf("add a sample value for %s", name)
		}
	}
	if len(shared) == 0 {
		t.Fatal("no shared fields")
	}
	post, err := row.post()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range shared {
		if got, want := reflect.ValueOf(post).FieldByName(name).Interface(), from.FieldByName(name).Interface(); got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
}
