package domain

import "testing"

func TestMessageMediaType(t *testing.T) {
	const webm = "\x1a\x45\xdf\xa3"
	const mp4 = "\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42"
	for _, tc := range []struct{ prefix, declared, want string }{
		{"<script>alert(1)</script>", "audio/mp4", "text/html"},
		{"ID3", "video/webm", "audio/mpeg"},
		{webm, "audio/webm; codecs=opus", "audio/webm"},
		{webm, "audio/mp4", "video/webm"},
		{mp4, "audio/mp4", "audio/mp4"},
		{mp4, "audio/webm", "video/mp4"},
		{"OggS\x00", "audio/ogg", "audio/ogg"},
		{"OggS\x00", "video/ogg", "video/ogg"},
		{"\x00\x00\x00\x14ftypqt  ", "", "video/quicktime"},
		{"\x00\x00\x00\x14ftypM4A ", "", "audio/mp4"},
		{"\x00\x00\x00\x14ftypM4A", "audio/mp4", "application/octet-stream"},
	} {
		d := Draft{Filename: "clip.mp4", File: []byte(tc.prefix), DeclaredType: tc.declared}
		if got := d.mediaType(); got != tc.want {
			t.Errorf("%q declared %q: got %q, want %q", tc.prefix, tc.declared, got, tc.want)
		}
	}
}
