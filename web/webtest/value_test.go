package webtest_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web/webtest"
)

func TestAssertValue(t *testing.T) {
	const body = `<input name="p[name]" value="outside">
	<form><input disabled name="p[name]" value="old">
	<template><input name="p[name]" value="stale"></template>
	<input name="p[id]" value="42" type="hidden">
	<input value=" Mint &amp; Tea " name="p[name]">
	<input name="p[empty]">
	<textarea name="p[blank]"></textarea>
	<input name="p[price]" type="number" value="0.25">
	<textarea name="p[notes]">
Pack &lt;two&gt;
Keep dry.</textarea></form>`
	w := httptest.NewRecorder()
	w.Body.WriteString(body)
	webtest.AssertValue(t, w, "p[name]", " Mint & Tea ")
	webtest.AssertValue(t, w, "p[price]", "0.25")
	webtest.AssertValue(t, w, "p[empty]", "")
	webtest.AssertValue(t, w, "p[blank]", "")
	webtest.AssertValue(t, w, "p[notes]", "Pack <two>\nKeep dry.")
	if w.Body.String() != body {
		t.Fatal("consumed response")
	}

	for _, fields := range []string{
		`<input name=other value=42>`,
		`<input name=n value=142>`,
		`<input name=n value=" 42 ">`,
		`<input name=n value=42><textarea name=n>42</textarea>`,
		`<input name=n value=42 type=hidden>`,
		`<input name=n value=42 type=checkbox checked>`,
		`<input name=n value=42 type=RADIO checked>`,
		`<input disabled name=n value=42>`,
		`<template><input name=n value=42></template>`,
		`<textarea name=n value=42></textarea>`,
	} {
		page := httptest.NewRecorder()
		page.Body.WriteString("<form>" + fields + "</form>")
		failure := &assertionFailure{TB: t}
		webtest.AssertValue(failure, page, "n", "42")
		if !strings.Contains(failure.message, `"n"`) {
			t.Errorf("expected a diagnostic naming n in %s, got %q", fields, failure.message)
		}
	}
}

func TestAssertControls(t *testing.T) {
	const body = `<form><input name="version" value="3" type="hidden">
	<input name="notify" value="0" type="hidden"><input name="notify" value="1" type="checkbox" checked>
	<template><input name="version" value="9"><input name="notify" type="checkbox"></template></form>
	<fieldset disabled><input name="p[name]" value="Cup"><input name="p[old]" value="1" type="checkbox">
	<select name="tags" multiple><option value="a">A</option></select><input name="go" value="Save" type="submit"></fieldset>`
	w := httptest.NewRecorder()
	w.Body.WriteString(body)
	webtest.AssertControlValue(t, w, "version", "3")
	webtest.AssertControlValue(t, w, "p[name]", "Cup")
	webtest.AssertChecked(t, w, "notify", true)
	webtest.AssertChecked(t, w, "p[old]", false)
	for name, check := range map[string]func(testing.TB){
		"wrong value":           func(t testing.TB) { webtest.AssertControlValue(t, w, "version", "9") },
		"missing control":       func(t testing.TB) { webtest.AssertControlValue(t, w, "other", "") },
		"hidden checkbox value": func(t testing.TB) { webtest.AssertControlValue(t, w, "notify", "0") },
		"value of a checkbox":   func(t testing.TB) { webtest.AssertControlValue(t, w, "p[old]", "1") },
		"multiple select":       func(t testing.TB) { webtest.AssertControlValue(t, w, "tags", "a") },
		"button":                func(t testing.TB) { webtest.AssertControlValue(t, w, "go", "Save") },
		"wrong state":           func(t testing.TB) { webtest.AssertChecked(t, w, "notify", false) },
		"state of a text input": func(t testing.TB) { webtest.AssertChecked(t, w, "p[name]", false) },
	} {
		failure := &assertionFailure{TB: t}
		check(failure)
		if failure.message == "" {
			t.Errorf("%s: passed", name)
		}
	}
}
