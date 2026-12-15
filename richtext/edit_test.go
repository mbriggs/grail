package richtext

import (
	"strings"
	"testing"
)

func TestRepairedEdits(t *testing.T) {
	tags := strings.Fields("div p li ol blockquote section b pre span a table tr td br script h1 figure svg")
	cases := 0
	for _, a := range tags {
		for _, b := range tags {
			for _, c := range tags {
				for _, x := range []string{
					"<" + a + "><" + b + "><" + c + ">x</" + a + ">y",
					"<" + a + "><" + b + ">x</" + a + "><" + c + ">y",
					"<" + a + "><" + b + ">x<" + c + ">y</" + b + ">z",
				} {
					cases++
					first, err := Parse(x)
					if err != nil {
						t.Fatalf("%q: %v", x, err)
					}
					edited, err := Parse(string(first.HTML))
					if edited != first || err != nil {
						t.Fatalf("%q: %q -> %q", x, first, edited)
					}
				}
			}
		}
	}
	if cases != 17496 {
		t.Fatalf("checked %d edits", cases)
	}
}

func TestStoredTreeRepair(t *testing.T) {
	const ref = `<action-text-attachment sgid="signed"></action-text-attachment>`
	for _, suffix := range []string{"", ref} {
		input := "<li><section><li>x</li>y" + suffix
		for range 2 {
			calls := 0
			d, err := Scan(input, func(token string) (string, error) { calls++; return token, nil })
			if err != nil {
				t.Fatal(err)
			}
			markup, index, err := d.Stored(map[string]string{"signed": "Ada"}, "?", "#")
			want := "• \n• x\ny"
			if suffix != "" {
				want += "#"
			}
			if err != nil || markup != "<li></li><li>x</li>y"+suffix || index != want || calls != strings.Count(input, "sgid=") {
				t.Fatalf("%q: %q, %q, %d checks, %v", input, markup, index, calls, err)
			}
			input = markup
		}
	}
}
