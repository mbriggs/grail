package model_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/model"
)

func TestCanonicalText(t *testing.T) {
	for raw, want := range map[string]string{
		"-0010.0200":              "-10.02",
		"000.000":                 "0",
		"-0":                      "0",
		"1.20":                    "1.2",
		"9007199254740993.001":    "9007199254740993.001",
		strings.Repeat("7", 1000): strings.Repeat("7", 1000),
	} {
		if got, ok := model.Decimal(raw); !ok || got != want {
			t.Fatalf("decimal %q became %q", raw, got)
		}
	}
	if _, ok := model.Decimal("1e9"); ok {
		t.Fatal("exponent")
	}
	const id = "80f17e58-2b65-4e9b-9cc5-626ed30a7085"
	if normalized, ok := model.UUID(strings.ToUpper(id)); !ok || normalized != id {
		t.Fatal(normalized)
	}
	if _, ok := model.UUID("80f17e58-2b654e9b-9cc5-626ed30a7085"); ok {
		t.Fatal("invalid UUID")
	}
}
