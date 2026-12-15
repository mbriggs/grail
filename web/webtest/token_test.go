package webtest

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestFormToken(t *testing.T) {
	const field = `<input type=hidden name=authenticity_token value="a&amp;b">`
	const other = `<input type=hidden name=authenticity_token value=other>`
	for _, tc := range []struct{ body, want string }{
		{field, ""},
		{"<template><form>" + other + "</form></template>", ""},
		{"<form>" + field + other + "</form>", ""},
		{"<form>" + field + `<input type=hidden name=authenticity_token></form>`, ""},
		{"<form>" + field + `<input disabled type=hidden name=authenticity_token value=other></form>`, "a&b"},
	} {
		doc, err := html.Parse(strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if got := formToken(doc); got != tc.want {
			t.Errorf("%s got %q want %q", tc.body, got, tc.want)
		}
	}
}
