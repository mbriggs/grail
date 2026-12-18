package web

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"unicode/utf8"
)

func TestOnlyEmoji(t *testing.T) {
	images := emojiImages{":campfire:": 1}
	for text, want := range map[string]bool{
		":campfire:": true, ":campfire: 🎉": true, "🎉": true,
		":campfire: time": false, ":nope:": false, "": false,
		"😄🤘": true, "Haha! 😄🤘": false, "🔥\nmultiple lines\n💯": false,
		"🔥 💯": false, "🔥:campfire:💯": true, "🔥 :campfire: 💯": false,
		"❤️": true, "👍🏽": true, "👩‍💻": false, "🎉\n": false,
		":campfire: :nope:": false, ":campfire: :campfire:": true,
		"\u00a0:campfire:": false,
	} {
		if images.OnlyEmoji(text) != want {
			t.Errorf("OnlyEmoji(%q) want %t", text, want)
		}
	}
	if (emojiImages{}).OnlyEmoji(":campfire:") {
		t.Fatal("removed emoji still enlarged")
	}
}

// SHA-256 of the concatenated UTF-8 scalars accepted by Campfire's
// String#all_emoji? in code point order under Ruby 4.0.10.
func TestEmojiScalars(t *testing.T) {
	var accepted []byte
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if utf8.ValidRune(r) && allEmoji.MatchString(string(r)) {
			accepted = utf8.AppendRune(accepted, r)
		}
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(accepted)); got != "c57a2b624b6868c77aac4c5a651dbeb555ad6b61f7a86a7ae7fd48d981822398" {
		t.Fatal(got)
	}
}
