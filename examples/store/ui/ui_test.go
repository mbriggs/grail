package ui

import (
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/helper"
)

func TestToolbar(t *testing.T) {
	t.Parallel()
	fill := func(slot *helper.Slot, body template.HTML) {
		t.Helper()
		if _, err := slot.FillBlock(helper.SlotOptions{}, func() (template.HTML, error) { return body, nil }); err != nil {
			t.Fatal(err)
		}
	}
	out, err := Components{}.ToolbarBlock(ToolbarOptions{helper.Attrs{Class: "tools", ID: "top"}}, func(bar *Toolbar) (template.HTML, error) {
		fill(&bar.Title, "<h1>Tea</h1>")
		fill(&bar.Actions, "<a>New</a>")
		return "", nil
	})
	if err != nil || strings.TrimSpace(string(out)) != "<div id=\"top\" class=\"row tools\"><h1>Tea</h1><a>New</a>\n</div>" {
		t.Fatal(out, err)
	}
	if _, err := (Components{}).ToolbarBlock(ToolbarOptions{}, func(*Toolbar) (template.HTML, error) { return "", nil }); err == nil {
		t.Fatal("a toolbar without a title")
	}
}
