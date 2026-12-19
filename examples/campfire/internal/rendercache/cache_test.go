package rendercache

import (
	"html/template"
	"strings"
	"testing"
)

func TestBudget(t *testing.T) {
	for _, value := range []string{"0", "-1", "", "invalid", "9223372036854775807"} {
		t.Setenv("CAMPFIRE_RESPONSE_CACHE_MB", value)
		if New().Set("body", "hello", 0) {
			t.Errorf("%q enabled storage", value)
		}
	}
	t.Setenv("CAMPFIRE_RESPONSE_CACHE_MB", "1")
	bodies, cards := New(), New()
	value := template.HTML(strings.Repeat("x", 500<<10))
	if !bodies.Set("same", value, 0) || !cards.Set("same", "card", 0) {
		t.Fatal("lost fractional MiB")
	}
	if got, ok := bodies.Get("same"); !ok || got != value {
		t.Fatal("colliding keys")
	}
	if cards.Set("oversized", template.HTML(strings.Repeat("x", 512<<10)), 0) {
		t.Fatal("exceeded half of total budget")
	}
}
