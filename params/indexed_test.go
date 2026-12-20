package params_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/params"
)

func TestIndexedCollections(t *testing.T) {
	codes := params.Indexed{Limit: 1, Fields: []string{"code"}}
	packs := params.Indexed{Limit: 2, Fields: []string{"id"}, Nested: map[string]params.Indexed{"codes": codes, "aliases": codes}}
	huge := strings.Repeat("9", 100)
	v := url.Values{
		"packs_note":                          {"x"},
		"unrelated":                           {"x"},
		"packs[" + huge + "][id]":             {"1"},
		"packs[" + huge + "][codes][1][code]": {"123"},
		"packs[7][codes][9][code]":            {"456"},
		"packs[7][aliases][1][code]":          {"789"},
	}
	rows, err := packs.Parse("packs", v)
	if err != nil || len(rows) != 2 || rows[1].Position != 1 || rows[1].Values.Get("id") != "1" || rows[0].Scope != "packs[7]" {
		t.Fatal(rows, err)
	}
	for name, want := range map[string]string{"aliases": "789", "codes": "456"} {
		got := rows[0].Children[name]
		if len(got) != 1 || got[0].IssuePath() != "packs[0]."+name+"[0]" || got[0].Values.Get("code") != want {
			t.Fatal(name, got)
		}
	}
	for _, key := range []string{"packs[1][id]", "packs[7][codes][8][code]", "packs[7][name]", "packs[07][id]", "packs[7][id][]", "packs[7][aliases]"} {
		v.Set(key, "")
		if _, err := packs.Parse("packs", v); !errors.Is(err, params.ErrIndexed) {
			t.Errorf("accepted %q: %v", key, err)
		}
		v.Del(key)
	}
}

func TestIndexedSlots(t *testing.T) {
	slots := []string{"red", "blue"}
	match := func(rows ...params.IndexedRow) ([]*params.IndexedRow, error) {
		return params.MatchIndexed(rows, "key", slots, func(s string) string { return s })
	}
	blue := params.IndexedRow{Position: 2, Values: url.Values{"key": {"blue"}, "label": {"a", "b"}}}
	got, err := match(blue)
	if err != nil || got[0].Scoped("unused") != nil || got[1].Position != 2 || len(got[1].Scoped("slots[1]")["slots[1][label]"]) != 2 {
		t.Fatal(got, err)
	}
	if _, err := match(params.IndexedRow{Values: url.Values{"key": {"green"}}}); !errors.Is(err, params.ErrRowConflict) {
		t.Fatal(err)
	}
	for _, rows := range [][]params.IndexedRow{{blue, blue}, {{}}, {{Values: url.Values{"key": {""}}}}, {{Values: url.Values{"key": {"blue", "red"}}}}} {
		if _, err := match(rows...); !errors.Is(err, params.ErrIndexed) {
			t.Fatal(rows, err)
		}
	}
}
