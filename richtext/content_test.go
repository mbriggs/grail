package richtext

import (
	"strings"
	"testing"
)

func TestContent(t *testing.T) {
	doc, err := Parse(`<p>Hello <strong>Fish &amp; chips</strong></p><div><s>s</s><u>u</u><mark>m</mark></div><pre data-language="go">a<br>b</pre>`)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Text != "Hello Fish & chips\n\nsum\na\nb" {
		t.Fatalf("%q", doc.Text)
	}
	if !strings.Contains(string(doc.HTML), `<pre data-language="go">a<br>b</pre>`) {
		t.Fatal(doc.HTML)
	}
}

func TestLinksAndFormatting(t *testing.T) {
	input := `<p id=x style="display:none" onclick="oops()"><img src=x>Hi<script>hidden</script><a href="java&#x73;cript:alert(1)">click</a><a href="data:text/html,hello">data</a><a href="https://example.org/" onmouseover=x>ok</a></p><svg><a href="https://example.org">x</a></svg>`
	doc, err := Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	if doc.HTML != `<p>Hi<a>click</a><a>data</a><a href="https://example.org/">ok</a></p>` {
		t.Fatal(doc.HTML)
	}
	if doc.Text != "Hiclickdataok" {
		t.Fatal(doc.Text)
	}
}

func TestListsAndTables(t *testing.T) {
	doc, err := Parse(`<ol><li>one</li><li>two</li></ol><table><tr><td>left</td><td>right</td></tr></table>`)
	if err != nil || !strings.Contains(doc.Text, "1. one\n2. two") || !strings.Contains(doc.Text, "left\tright") || !strings.Contains(string(doc.HTML), "<table>") {
		t.Fatal(doc, err)
	}
	again, err := Parse(string(doc.HTML))
	if err != nil || again != doc {
		t.Fatal("format changed on edit", again, err)
	}
}
