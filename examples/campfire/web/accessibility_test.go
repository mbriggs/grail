package web_test

import (
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

// A whole visit to a room without a mouse.
func TestBrowsersKeyboard(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "keyboard", token, second)
}

func TestBrowsersAnnouncements(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	seedRoomPosts(t, db, 90)
	runRoomBrowser(t, db, "announcements", token, second)
}

// axe reads the same page in every engine, so one is enough.
func TestBrowserAccessibility(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	axe := testcases.Reference(t, "GRAIL_AXE")
	db, token, second := twoReaders(t)
	addPromptEmojis(t, db)
	runRoomBrowser(t, db, "accessibility", token, second, axe)
}

func TestBrowsersDeletedDrafts(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "deleted-drafts", token, second)
}

// A save that fails must leave what was typed on the page.
func TestBrowsersKeptDrafts(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	runRoomBrowser(t, db, "kept-drafts", token)
}
