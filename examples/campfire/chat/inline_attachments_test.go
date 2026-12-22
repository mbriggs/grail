package chat

import (
	"testing"

	"github.com/mbriggs/grail/examples/campfire/opengraph"
)

func TestInlineAttachmentKinds(t *testing.T) {
	t.Parallel()
	m := inlineMedia{previews: previews{"preview:0": {Title: "News"}}}
	for _, tc := range []struct{ id, contentType, plain, missing string }{
		{"7", "application/vnd.campfire.mention", "@Ada", "@someone"},
		{"emoji:7", "application/vnd.campfire.custom-emoji", "Ada", "☒"},
		{"file:7", "application/vnd.campfire.file", "Ada", "[file unavailable]"},
		{"preview:0", opengraph.ContentType, "", "@someone"},
	} {
		kind := m.attachment(tc.id)
		contentType, _ := kind.editor("Ada")
		if contentType != tc.contentType || kind.plain("Ada") != tc.plain || kind.missing() != tc.missing {
			t.Errorf("%s: %q %q %q", tc.id, contentType, kind.plain("Ada"), kind.missing())
		}
	}
	// A new kind must never fall back to a mention and link to a profile.
	defer func() {
		if recover() == nil {
			t.Error("accepted an unknown attachment kind")
		}
	}()
	m.attachment("room:7")
}
