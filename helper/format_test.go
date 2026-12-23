package helper_test

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/helper"
)

func TestFormatting(t *testing.T) {
	t.Parallel()
	var h helper.Base
	safe, err := h.Sanitize(`<b onclick="x()">Hi</b><script>steal()</script><a href="javascript:x">a</a><img src=x onerror=y>`)
	if err != nil || strings.ContainsAny(string(safe), "()") || strings.Contains(string(safe), "javascript") || strings.Contains(string(safe), "<img") || !strings.Contains(string(safe), "Hi</") {
		t.Fatal(safe, err)
	}
	at := time.Date(2026, 12, 23, 9, 5, 0, 0, time.FixedZone("", -5*3600))
	block := func() (template.HTML, error) { return "<b>today</b>", nil }
	for name, test := range map[string]struct {
		run  func() (template.HTML, error)
		want string
	}{
		"text is escaped":  {func() (template.HTML, error) { return h.SimpleFormat("<i>a</i>") }, `<p>&lt;i&gt;a&lt;/i&gt;</p>`},
		"markup is kept":   {func() (template.HTML, error) { return h.SimpleFormat(template.HTML("<i>a</i>")) }, `<p><i>a</i></p>`},
		"wrapper":          {func() (template.HTML, error) { return h.SimpleFormat("a", helper.ParagraphOptions{WrapperTag: "div"}) }, `<div>a</div>`},
		"highlight escape": {func() (template.HTML, error) { return h.Highlight("<b>tea</b>", []any{"<B>", nil}) }, `<mark>&lt;b&gt;</mark>tea&lt;/b&gt;`},
		"named phrase":     {func() (template.HTML, error) { return h.Highlight("tea", time.Month(1)) }, `tea`},
		"kept breaks": {func() (template.HTML, error) {
			return h.SimpleFormat(template.HTML("<a title=\"x\n\ny\">t</a>\n<pre>1\n\n2</pre>"))
		}, "<p><a title=\"x\n\ny\">t</a>\n<br><pre>1\n\n2</pre></p>"},
		"global phone": {func() (template.HTML, error) { return h.PhoneTo("+14165551234", "") }, `<a href="tel:+14165551234">+14165551234</a>`},
		"time":         {func() (template.HTML, error) { return h.TimeTag(at) }, `<time datetime="2026-12-23T09:05:00-05:00">December 23, 2026 09:05</time>`},
		"time format":  {func() (template.HTML, error) { return h.TimeTag(at, helper.TimeOptions{Format: "2 Jan"}) }, `<time datetime="2026-12-23T09:05:00-05:00">23 Dec</time>`},
		"time block":   {func() (template.HTML, error) { return h.TimeTagBlock(at, helper.TimeOptions{}, block) }, `<time datetime="2026-12-23T09:05:00-05:00"><b>today</b></time>`},
	} {
		if got, err := test.run(); err != nil || string(got) != test.want {
			t.Errorf("%s: %s %v, want %s", name, got, err, test.want)
		}
	}
	if _, err := h.Highlight("a", map[string]bool{"a": true}); err == nil {
		t.Error("highlighted a group")
	}
	for offset, want := range map[time.Duration]string{-72 * time.Hour: "3 days ago", 72*time.Hour + time.Minute: "in 3 days"} {
		if got, err := h.RelativeTimeInWords(time.Now().Add(offset)); err != nil || got != want {
			t.Error(got, err)
		}
	}
	if _, err := h.RelativeTimeInWords("soon"); err == nil {
		t.Error("read a time from text")
	}
	if got := h.DomID("review", int64(7)); got != "review_7" {
		t.Error(got)
	}
}
