package chat

import (
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/rendercache"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestPresentationReuse(t *testing.T) {
	// Exercise reuse even when the surrounding process has disabled caches.
	t.Setenv("CAMPFIRE_RESPONSE_CACHE_MB", "64")
	previous := presentations
	t.Cleanup(func() { presentations = previous })
	presentations = rendercache.New()
	db, _ := presenceDB(t)
	ctx := t.Context()
	const text = "A reusable <strong>safe</strong> body https://example.org"
	read := func(source string) Body {
		t.Helper()
		rows, err := messageBodies(ctx, sqlite.Wrap(db), 1, []string{source}, "")
		if err != nil {
			t.Fatal(err)
		}
		return rows[0].content
	}
	first := read(text)
	key := string(first.HTML)
	if !strings.Contains(string(first.Linked()), `href="https://example.org"`) {
		t.Fatal(first)
	}
	if _, hit := presentations.Get(key); !hit {
		t.Fatal("ordinary body was not retained")
	}
	// A distinctive value proves a second scan uses the cached presentation.
	presentations.Set(key, "cached", 0)
	if got := read(text).Linked(); got != "cached" {
		t.Fatal(got)
	}
	if got := read(text + " edited").Linked(); !strings.HasSuffix(string(got), " edited") {
		t.Fatal(got)
	}
	slot := read(`<action-text-attachment sgid="bad"></action-text-attachment>`)
	if !strings.Contains(string(slot.Linked()), "@someone") {
		t.Fatal(slot)
	}
	if _, hit := presentations.Get(string(slot.HTML)); hit {
		t.Fatal("unresolved signed attachment retained")
	}
	large := Body{ordinary: true}
	large.HTML = escapedText(strings.Repeat("x", (1<<20)+1))
	if large.Linked() != large.HTML {
		t.Fatal("large body changed")
	}
	if _, hit := presentations.Get(string(large.HTML)); hit {
		t.Fatal("oversized body retained")
	}
}

func BenchmarkPresentation(b *testing.B) {
	b.Run("plain", func(b *testing.B) {
		const body = "<p>A reusable <strong>safe</strong> body</p>"
		b.ReportAllocs()
		for b.Loop() {
			if messageLinks.AutoLink(body) != body {
				b.Fatal("plain text changed")
			}
		}
	})
	for _, tc := range []struct {
		name   string
		cached bool
	}{{"direct", false}, {"reuse", true}} {
		b.Run(tc.name, func(b *testing.B) {
			body := Body{ordinary: tc.cached}
			body.HTML = template.HTML(`<p>Read <strong>this</strong> https://example.org/a?b=1&amp;c=2, or email me@example.org.</p>`)
			want := body.Linked()
			b.ReportAllocs()
			for b.Loop() {
				if got := body.Linked(); got != want {
					b.Fatal(got)
				}
			}
		})
	}
}
