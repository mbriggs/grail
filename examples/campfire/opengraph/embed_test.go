package opengraph

import (
	"strings"
	"testing"
)

func TestPreviewURLs(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert(1)", "data:text/plain,no", "//news.example", "/rooms/1", "https:/rooms/1", "http://:80",
		"http://once.campfire.test:444", "https://OnCe.campfire.test./rooms", "https://%6fnce.campfire.test/", "https://once。campfire.test/",
		"http://127.1", "http://0177.0.0.1", "http://2130706433", "http://1.2.3.0xff", "http://[::1]", "http://localhost", "http://203.0.113.10",
	} {
		p := Preview{URL: raw, Image: raw, Title: "keep me"}.ForHost("once.campfire.test:3000")
		if p.URL != "" || p.Image != "" || p.Title != "keep me" {
			t.Fatal(raw, p)
		}
	}
	p := Preview{URL: "https://xn--bcher-kva.example/", Image: "http://img.example/photo", Title: strings.Repeat("🍎", 281), Description: strings.Repeat("a", 560)}
	got := p.ForHost("campfire.test")
	if got.URL != p.URL || got.Image != p.Image || got.Title != strings.Repeat("🍎", 279)+"…" || got.Description != p.Description {
		t.Fatal(got)
	}
}

func TestEmbed(t *testing.T) {
	p := Preview{URL: "https://twitter.com/u/status/1", Title: "<strong>News</strong>", Description: "A & B", Image: `https://pbs.twimg.com/profile_images/a.png?from=" style="outline:9px solid red`}.ForHost("chat.example")
	markup := string(p.HTML())
	for _, s := range []string{`og-embed--twitter-avatar`, `&lt;strong&gt;`, `A &amp; B`, `?from=&#34; style=&#34;outline`} {
		if !strings.Contains(markup, s) {
			t.Fatal(markup)
		}
	}
	if !p.Matches("https://x.com/u/status/1?s=20") || p.Matches("https://x.com/u/status/2") || p.Matches("See "+p.URL) {
		t.Fatal("solo link")
	}
	p.Image = "https://pbs.twimg.com/media/image.jpg"
	if strings.Contains(string(p.HTML()), "og-embed--twitter-avatar") {
		t.Fatal("content image rendered as an avatar")
	}
	p.URL = "https://news.example/a?b=1"
	if p.Matches("https://news.example/a?b=2") {
		t.Fatal("dropped query")
	}
}
