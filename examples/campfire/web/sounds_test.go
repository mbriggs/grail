package web_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestMessageSounds(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("assets/*.mp3")
	if err != nil || len(files) != 56 {
		t.Fatal("sound catalog", len(files), err)
	}
	view := helpers.MessageHelper{}
	render := web.LoadMessageStreams().Append
	var names []string
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".mp3")
		names = append(names, name)
		post := chat.Post{Avatar: "/users/1/avatar"}
		post.Body.Text = "/play " + name
		sound := view.Sound(post)
		if sound.Name != name {
			t.Fatalf("unknown command %q", name)
		}
		body, err := render(post)
		if err != nil || !bytes.Contains(body, []byte(`data-src="/`+file+`"`)) {
			t.Fatalf("%s: %s %v", name, body, err)
		}
		if sound.Image != "" {
			if _, err := os.Stat("assets/" + sound.Image); err != nil {
				t.Fatal(err)
			}
		} else if sound.Text == "" {
			t.Fatal("missing label", name)
		}
		post.Filename = "recording.mp3"
		if view.Sound(post).Name != "" {
			t.Fatal("caption played a sound", name)
		}
	}

	if view.SoundNames() != strings.Join(names, " ") {
		t.Fatal("composer catalog differs from the playable sounds")
	}

	db, _, _ := twoReaders(t)
	for _, input := range []string{
		"<p>/play <strong>bell</strong></p>", " /play bell ", "<p> /play bell</p>", "<p>/play bell </p>",
		"/play Bell", "/play missing", "/play  bell", "/play bell!", "/play bell<br>later",
	} {
		want := input == "<p>/play <strong>bell</strong></p>" || input == " /play bell "
		draft := chat.Draft{Body: input}
		body, err := draft.Publish(t.Context(), events.Store{DB: sqlite.Wrap(db)}, 1, 1, render)
		if err != nil || bytes.Contains(body, []byte("<message-sound ")) != want {
			t.Fatalf("%q: %s %v", input, body, err)
		}
	}
}
