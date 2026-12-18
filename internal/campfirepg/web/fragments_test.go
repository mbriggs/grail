package web

import (
	"crypto/sha256"
	"html/template"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
)

func TestEditedMessageFragments(t *testing.T) {
	fragments.Clear()
	t.Cleanup(fragments.Clear)
	first := chat.Message{ID: 42, BodyHtml: "<strong>before</strong>"}
	edit := first
	edit.BodyHtml = "<em>after</em><script>ignored()</script>"
	before, after := formatted(first), formatted(edit)
	if !strings.Contains(string(before), "before") || !strings.Contains(string(after), "after") || strings.Contains(string(after), "script") {
		t.Fatal(before, after)
	}
	old := sha256.Sum256([]byte(first.BodyHtml))
	if _, hit := fragments.WithVersion(string(old[:])).Get("42"); hit {
		t.Fatal("edit left a second cache entry")
	}
	if got, hit := fragments.Get("42"); !hit || got != after {
		t.Fatal(got, hit)
	}
	// Different snapshots of the same message may render concurrently. Each
	// response must match its own input even when the last writer is older.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 30 {
				if formatted(first) != before || formatted(edit) != after {
					t.Error("cross-version fragment")
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestArticleInputs(t *testing.T) {
	p := timelineFixture(1)
	msg := p.Messages[0]
	msg.Filename = "Track.mp3"
	msg.UpdatedAt = time.Unix(1000, 1000)
	msg.ByteSize = 4096
	msg.Boosts = []chat.Boost{{BoosterID: 7, Booster: msg.Creator, Content: "hello"}}
	card, err := p.Images.card(msg)
	if err != nil {
		t.Fatal(err)
	}
	s := messageViews.Snapshot()
	store := cache.NewMemory[template.HTML](1 << 20)
	check := func(t *testing.T, m messageCard, cache web.FragmentStore) template.HTML {
		t.Helper()
		want, err := articleView.Render(s, ApplicationHelper{}, m)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			got, err := m.render(s, cache)
			if err != nil || got != want {
				t.Fatalf("got %s, want %s: %v", got, want, err)
			}
		}
		return want
	}
	base := check(t, card, store)
	for name, edit := range map[string]func(*messageCard){
		"id":         func(m *messageCard) { m.ID++ },
		"room":       func(m *messageCard) { m.RoomID++ },
		"name":       func(m *messageCard) { m.CreatorName = "renamed" },
		"author":     func(m *messageCard) { m.CreatorID++ },
		"client":     func(m *messageCard) { m.ClientMessageID = "different" },
		"sent":       func(m *messageCard) { m.CreatedAt = m.CreatedAt.Add(time.Microsecond) },
		"text":       func(m *messageCard) { m.Body = "<p>edit</p>" },
		"emoji":      func(m *messageCard) { m.OnlyEmoji = true },
		"attachment": func(m *messageCard) { m.Filename = "updated.mp3" },
		"bytes":      func(m *messageCard) { m.ByteSize++ },
		"preview":    func(m *messageCard) { m.HasPreview = true },
		"revision":   func(m *messageCard) { m.UpdatedAt = m.UpdatedAt.Add(time.Microsecond) },
		"booster":    func(m *messageCard) { m.Boosts[0].Name = "new name" },
		"boost":      func(m *messageCard) { m.Boosts[0].Text = "other" },
		"unboost":    func(m *messageCard) { m.Boosts = nil },
	} {
		t.Run(name, func(t *testing.T) {
			edited := card
			edited.Boosts = slices.Clone(card.Boosts)
			edit(&edited)
			if check(t, edited, store) == base {
				t.Fatal("edit ineffective")
			}
			check(t, card, store)
		})
	}
	// A nil store would panic on any read or write of private controls.
	for _, anchor := range []bool{true, false} {
		private := card
		private.Anchor = anchor
		private.Editable = !anchor
		if check(t, private, nil) == base {
			t.Fatal("private controls missing")
		}
	}
}
