package helper

import "testing"

func BenchmarkElement(b *testing.B) {
	b.ReportAllocs()
	options := Attrs{Class: []any{"btn", map[string]any{"active": true}}, Data: map[string]any{"turbo_frame": "cart"}}
	for b.Loop() {
		if _, err := Element("a", "Cart", options, "href", "/cart"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWithDefaults(b *testing.B) {
	b.ReportAllocs()
	own := Attrs{Class: "btn", Role: "button"}
	for b.Loop() {
		_ = Attrs{ID: "cart", Class: "wide"}.WithDefaults(own)
	}
}
