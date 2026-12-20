package opengraph

import (
	"strings"
	"testing"
)

func TestCardURLs(t *testing.T) {
	const host = "once.campfire.test:3000"
	const title = "<b>Title</b>"
	const caption = "<img src=x onerror=alert(1)>"
	check := func(href, image, wantLink, wantImage string) {
		t.Helper()
		p := Preview{Title: title, Description: caption, URL: href, Image: image}.ForHost(host)
		if p.URL != wantLink || p.Image != wantImage || p.Title != title || p.Description != caption {
			t.Fatal(p)
		}
		markup := string(p.HTML())
		if strings.Contains(markup, "<a ") != (wantLink != "") ||
			strings.Contains(markup, "<img ") != (wantImage != "") ||
			!strings.Contains(markup, "&lt;b&gt;Title&lt;/b&gt;") ||
			!strings.Contains(markup, "&lt;img src=x onerror=alert(1)&gt;") {
			t.Fatal(markup)
		}
		if wantLink != "" && !strings.Contains(markup, `rel="noreferrer" target="_blank"`) {
			t.Fatal(markup)
		}
	}
	const link = "https://example.com/page"
	const image = "http://example.com/image.png"
	check(link, image, link, image)
	const puny = "https://xn--80aswg.xn--p1ai/page"
	check(puny, puny, puny, puny)
	for _, bad := range []string{
		"javascript:alert(1)",
		"data:text/html,pwned",
		"vbscript:msgbox(1)",
		"//example.com/image.png",
		"/rooms/1",
		"rooms/1",
		"",
		"http://exa mple.com/ ",
		"https:/rooms/1",
		"https:rooms/1",
		"http:/rooms/1",
		"https://",
		"http://:80/rooms/1",
		"https://once.campfire.test/rooms/1",
		"http://once.campfire.test/rooms/1",
		"https://ONCE.Campfire.Test/rooms/1",
		"https://once.campfire.test./rooms/1",
		"https://%6fnce.campfire.test/rooms/1",
		"https://%77ww.example.com/x.png",
		"http://127.0.0.1/rooms/1",
		"http://2130706433/rooms/1",
		"http://0177.0.0.1/rooms/1",
		"http://0x7f.0.0.1/rooms/1",
		"http://1.2.3.0xff/rooms/1",
		"http://[::1]/rooms/1",
		"http://localhost/rooms/1",
		"https://203.0.113.10/image.png",
	} {
		check(bad, bad, "", "")
		check(link, bad, link, "")
		check(bad, image, "", image)
	}
}
