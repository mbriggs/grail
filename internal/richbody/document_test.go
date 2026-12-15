package richbody

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestScanMany(t *testing.T) {
	const valid = `<action-text-attachment sgid="valid"></action-text-attachment>`
	const bad = `<action-text-attachment sgid="bad">spoof</action-text-attachment>`
	const missing = `<action-text-attachment></action-text-attachment>`
	calls := map[string]int{}
	verify := func(token string) (string, error) {
		calls[token]++
		if token == "valid" && calls[token] == 1 {
			return "member", nil
		}
		return "member", errors.New("rejected")
	}
	docs, err := ScanMany([]string{"<b>plain</b>", valid + bad + valid, missing + valid + bad}, verify)
	if err != nil || len(docs) != 3 {
		t.Fatal(err, len(docs))
	}
	if !maps.Equal(calls, map[string]int{"valid": 1, "bad": 1}) {
		t.Fatal(calls)
	}
	for i, want := range [][]string{nil, {"member", "", "member"}, {"", "member", ""}} {
		got := docs[i].References()
		if !slices.Equal(got, want) {
			t.Fatal(i, got)
		}
		// The caller can reorder its lookup without changing the document.
		for j := range got {
			got[j] = "other"
		}
	}
	labels := map[string]string{"member": "<Ada>", "other": "wrong", "": "forged"}
	plain, err := docs[0].Display(labels, "?")
	if err != nil || plain.HTML != "<b>plain</b>" || plain.Text != "plain" {
		t.Fatal(plain, err)
	}
	markup, err := docs[1].Stored(labels, "&")
	if err != nil || markup != valid+"&amp;"+valid {
		t.Fatal(markup, err)
	}
	edit, err := docs[2].Editor(labels, "&")
	if err != nil || string(edit.HTML) != "&amp;"+strings.Replace(valid, "></", ">&lt;Ada&gt;</", 1)+"&amp;" {
		t.Fatal(edit, err)
	}
	shown, err := docs[2].Display(labels, "&")
	if err != nil || shown.HTML != "&amp;&lt;Ada&gt;&amp;" || shown.Text != "&<Ada>&" {
		t.Fatal(shown, err)
	}
	revoked, err := docs[2].Stored(nil, "?")
	if err != nil || revoked != "???" {
		t.Fatal(revoked, err)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", docs[1], docs[1]), "valid") {
		t.Fatal("printed source")
	}
	again, err := ScanMany([]string{valid}, verify)
	if err != nil || calls["valid"] != 2 || !slices.Equal(again[0].References(), []string{""}) {
		t.Fatal("reused verification across scans", err)
	}
}

func TestScanFailure(t *testing.T) {
	if docs, err := ScanMany([]string{"hello"}, nil); err == nil || docs != nil {
		t.Fatal("missing verifier")
	}
	verify := func(string) (string, error) { return "member", nil }
	if docs, err := ScanMany([]string{"hello", strings.Repeat("<div>", 102)}, verify); err == nil || docs != nil {
		t.Fatal("returned a partial page")
	}
}
