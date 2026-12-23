package main

import (
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

func TestHighlight(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"a.go", "return c.find(ctx, nil, 5) // go", "[k return] c.[f find](ctx, [n nil], [n 5]) [c // go]"},
		{"a.go", "var end map[string]int", "[k var] end [k map][[t string]][t int]"},
		{"a.go", "/* one\ntwo */ x := `a\nb`", "[c /* one\ntwo */] x := [s `a\nb`]"},
		{"a.go", "x := \"open\ny := 1", "x := [s \"open]\ny := [n 1]"},
		{"a.go", "x := 1\n\ty", "x := [n 1]\n\ty"},
		{"a.html.grail", `<li class="b">{{ row.Name }}</li>`, `<[f li] [t class]=[s "b"]>[k {{] row.Name [k }}]</[f li]>`},
		{"a.html.grail", `<a{% if x > "q" %} href="{{ p(1) }}"{% end %}>`, `<[f a][k {%] [k if] x > [s "q"] [k %}] [t href]=[s "][k {{] [f p]([n 1]) [k }}][s "][k {%] [k end] [k %}]>`},
		{"a.html.grail", `{{ "}}" }}<p>`, `[k {{] [s "}}"] [k }}]<[f p]>`},
		{"a.html.grail", "{{ row.\n{{ x }}", "[k {{] row.\n[k {{] x [k }}]"},
		{"a.html.grail", "<!-- {{ x }} -->", "[c <!-- ][k {{] x [k }}][c  -->]"},
		{"a.html.grail", "{{ row.\n<p>", "[k {{] row.\n<[f p]>"},
		{"a.html.grail", "{% for do in data.end do |x|", "[k {%] [k for] [k do] [k in] data.end [k do] |x|"},
		{"a.html.grail", "{% render \"x\" %}{", "[k {%] [k render] [s \"x\"] [k %}]{"},
		{"a.text.grail", "<p> {% end %}", "<p> [k {%] [k end] [k %}]"},
		{"a.go", "x := `é\r\n\r\né`\r\n/* é\r\né */ y // é\r\nz", "x := [s `é\r\n\r\né`]\r\n[c /* é\r\né */] y [c // é\r]\nz"},
		{"a.txt", "var x", "var x"},
	} {
		got := ""
		for _, p := range highlight(tc.name, tc.src).pieces(0, len(tc.src)) {
			if p.Class == "" {
				got += p.Text
			} else {
				got += "[" + p.Class + " " + p.Text + "]"
			}
		}
		if got != tc.want {
			t.Errorf("%q:\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

// Every prefix of a file is a plausible unfinished edit.
func TestHighlightKeepsText(t *testing.T) {
	t.Parallel()
	root := os.DirFS("../../examples/campfire/web")
	files := 0
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if ext := path.Ext(name); err != nil || d.IsDir() || ext != ".go" && ext != ".grail" {
			return err
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		files++
		for _, n := range []int{len(data), len(data) / 2, len(data) / 3} {
			src := string(data[:n])
			line := sourceLine{Before: highlight(name, src).pieces(0, n)}
			if line.text() != src {
				t.Errorf("%s changed at length %d", name, n)
			}
		}
		return nil
	})
	if err != nil || files < 50 {
		t.Fatal(files, err)
	}
}

// A file full of unfinished tags is still read only once. One long file should
// take about as long as the same text in 16 short ones, however slow the
// machine is. Reading to the end for every tag would take 16 times as long.
func TestHighlightUnclosed(t *testing.T) {
	t.Parallel()
	const parts, size = 16, maxSource / 16
	for _, line := range []string{"{{ x\n", "{% \"\n", "{{ `\n", "{{ ` ` \n", "<a \"\n"} {
		long := strings.Repeat(line, size/len(line))
		short := strings.Repeat(line, size/parts/len(line))
		var whole, split time.Duration
		for range 5 { // Other tests can interrupt either half.
			start := time.Now()
			highlight("a.html.grail", long)
			whole = time.Since(start)
			start = time.Now()
			for range parts {
				highlight("a.html.grail", short)
			}
			if split = time.Since(start); whole < 6*split {
				break
			}
		}
		if whole >= 6*split {
			t.Errorf("%q took %s whole and %s in parts", line, whole, split)
		}
	}
}
