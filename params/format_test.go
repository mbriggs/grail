package params_test

import (
	"mime/multipart"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/params"
)

func TestFormattedFields(t *testing.T) {
	type input struct {
		Ref   *string `form:"ref" control:"uuid"`
		Price string  `form:"price" control:"decimal"`
	}
	fields := params.Tagged[input]("line").Must()
	const id = "10ac3268-a6ab-4d35-bd42-8bbc09d2e68f"
	got, err := fields.Apply(input{}, url.Values{"line[ref]": {strings.ToUpper(id)}, "line[price]": {"-0009007199254740993.01000000000000000300"}})
	if err != nil || got.Ref == nil || *got.Ref != id || got.Price != "-9007199254740993.010000000000000003" {
		t.Fatal(got, err)
	}
	for _, raw := range []string{"", "null", "\u00a00", "1.", ".5", "00.1.0", "1e999999", "NaN", "-Infinity", "7\x00", strings.Repeat("0", 1001)} {
		next, decimalErr := fields.Apply(got, url.Values{"line[price]": {raw}, "line[ref]": {""}})
		if decimalErr == nil || next != got {
			t.Fatalf("accepted decimal %q: %+v", raw, next)
		}
	}
	for _, raw := range []string{id[:35], "X" + id[1:], strings.ReplaceAll(id, "-", ""), "{" + id + "}", id + " "} {
		if next, uuidErr := fields.Apply(got, url.Values{"line[ref]": {raw}}); uuidErr == nil || next != got {
			t.Fatal(raw, next)
		}
	}
	cleared, err := fields.Apply(got, url.Values{"line[ref]": {""}, "line[price]": {"-0.000"}})
	if err != nil || cleared.Ref != nil || cleared.Price != "0" || *got.Ref != id {
		t.Fatal(cleared, err)
	}
	obj, ok := params.JSONObject([]byte(`{"ref":null,"price":"-000.0"}`))
	next, err := fields.ApplyJSON(got, obj)
	if !ok || err != nil || next != cleared {
		t.Fatal(next, err)
	}
	for _, data := range []string{`{"price":1.2}`, `{"price":null}`, `{"ref":12}`, `{"price":"1e7"}`} {
		obj, _ := params.JSONObject([]byte(data))
		if next, err := fields.ApplyJSON(got, obj); err == nil || next != got {
			t.Fatal(data, next, err)
		}
	}
	file := &multipart.Form{File: map[string][]*multipart.FileHeader{"line[ref]": {{Filename: "x"}}}}
	if next, err := fields.ApplyMultipart(got, file); err == nil || next != got {
		t.Fatal("file under scalar key", next)
	}
	if params.Tagged[struct {
		N int `form:"n" control:"uuid"`
	}]("item").Err() == nil {
		t.Fatal("accepted UUID on an integer")
	}
}
