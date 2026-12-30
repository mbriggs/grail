package helper

import "testing"

func TestAttributeNames(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"popovertarget": true, "x-on.click:once": true, "_private": true, "ariaLabel": true, "a1": true,
		"": false, "1a": false, "-a": false, "a b": false, `a"`: false, "a>": false, "a=": false, "é": false,
		"\u212aey": false, // The Kelvin sign, whose small letter is k.
		"onclick":  false, "OnClick": false, "href": false, "SRC": false, "data-": false,
	} {
		if got := CheckAttribute(name) == nil; got != want {
			t.Errorf("CheckAttribute(%q) allowed: %v", name, got)
		}
	}
	for name, want := range map[string]bool{"p": true, "h1": true, "turbo-frame": true, "": false, "1h": false, "Div": false, "a b": false, "_a": false, "script": false} {
		if _, err := Element(name, "", Attrs{}); (err == nil) != want {
			t.Errorf("Element(%q): %v", name, err)
		}
	}
}
