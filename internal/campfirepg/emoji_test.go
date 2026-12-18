package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
)

func TestBrowserEmoji(t *testing.T) { runBrowser(t, "emoji") }

func TestCustomEmoji(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, data, nil), 302, "/")
	const path = "/account/custom_emojis"
	const field = "custom_emoji[image]"
	pic, err := os.ReadFile("web/assets/campfire-icon.png")
	check(t, err)
	expect(t, bea.request(path, nil, nil), 200, "")
	fields := url.Values{"custom_emoji[name]": {" :Wa:ve_+-: "}, "custom_emoji[creator_id]": {"1"}}
	for _, bad := range [][]byte{nil, []byte("wrong"), pic[:40], make([]byte, chat.MaxEmojiSize+1)} {
		expect(t, bea.requestFile(path, fields, field, "fake.jpg", bad), 422, "")
	}
	for _, bad := range []string{"", "x y", "é", "123456789012345", "a\x00b", "bad\nname"} {
		expect(t, bea.requestFile(path, url.Values{"custom_emoji[name]": {bad}}, field, "x.png", pic), 422, "")
	}
	expect(t, bea.requestFile(path, fields, field, "icon.jpg", pic), 302, path)
	entries, err := chat.Emojis(ctx, db)
	check(t, err)
	if len(entries) != 1 || entries[0].Name != "wave_+-" || *entries[0].CreatorID != 2 {
		t.Fatal(entries)
	}
	expect(t, newBrowser(web.Routes(db)).request(path+"/1", nil, nil), 302, "/session/new")
	res := ada.request(path+"/1", nil, nil)
	expect(t, res, 200, "")
	cfg, err := png.DecodeConfig(bytes.NewReader(res.Body.Bytes()))
	check(t, err)
	if cfg.Width > 128 || cfg.Height > 128 || res.Header().Get("Content-Type") != "image/png" {
		t.Fatal(cfg)
	}
	policy := url.Values{"_method": {"PATCH"}, "account[settings][restrict_custom_emoji_to_administrators]": {"0", "1"}}
	expect(t, bea.request("/account", policy, nil), 403, "")
	expect(t, ada.request("/account", policy, nil), 302, "/account/edit")
	if strings.Contains(bea.request(path, nil, nil).Body.String(), "add-emoji") {
		t.Fatal("member upload form still visible")
	}
	expect(t, bea.requestFile(path, fields, field, "icon.png", pic), 403, "")
	if err := (chat.User{ID: 2, Role: "administrator", Status: "active"}).AddEmoji(ctx, db, "spoof", pic); !errors.Is(err, chat.ErrForbidden) {
		t.Fatal(err)
	}
	fields.Set("custom_emoji[name]", "12345678901234")
	expect(t, ada.requestFile(path, fields, field, "icon.png", pic), 302, path)
	remove := url.Values{"_method": {"DELETE"}}
	expect(t, bea.request(path+"/2", remove, nil), 403, "")
	expect(t, bea.request(path+"/1", remove, nil), 302, path)
	expect(t, ada.request(path+"/1", nil, nil), 404, "")
	expect(t, ada.request(path+"/2", remove, nil), 302, path)

	frame := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.White, color.Black})
	var animation bytes.Buffer
	check(t, gif.EncodeAll(&animation, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{5, 10}}))
	expect(t, ada.requestFile(path, fields, field, "icon.gif", animation.Bytes()), 302, path)
	animated := bea.request(path+"/3", nil, nil)
	expect(t, animated, 200, "")
	if animated.Header().Get("Content-Type") != "image/gif" || !bytes.Equal(animated.Body.Bytes(), animation.Bytes()) {
		t.Fatal("animation lost")
	}

	results := make(chan error, 2)
	for _, name := range []string{" :WAVE: ", "wave"} {
		go func() { results <- (chat.User{ID: 1}).AddEmoji(ctx, db, name, pic) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, chat.ErrEmojiTaken) {
		t.Fatal(first, second)
	}
}

func TestCustomEmojiRendering(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	ada, _ := installed(t, db)
	user := chat.User{ID: 1}
	pic, err := os.ReadFile("web/assets/campfire-icon.png")
	check(t, err)
	check(t, user.AddEmoji(ctx, db, "wave", pic))
	m, err := user.Post(ctx, db, 1, chat.Post{Body: `<p>:not<strong>:wave:</strong> &lt;b&gt; :unknown: <a href="https://example.org/:wave:">hello</a> <code>:wave:</code></p><pre>:wave:</pre>`, Rich: true})
	check(t, err)
	check(t, user.BoostMessage(ctx, db, 1, m.ID, "<i>:wave:"))
	_, err = user.Post(ctx, db, 1, chat.Post{Body: "<i>:wave::wave:"})
	check(t, err)
	const image = `src="/account/custom_emojis/1" alt=":wave:" title=":wave:"`
	for _, path := range []string{"/rooms/1", "/rooms/1/@1", "/searches?q=wave"} {
		r := ada.request(path, nil, nil)
		expect(t, r, 200, "")
		body := r.Body.String()
		if strings.Count(body, image) != 4 || strings.Count(body, `&lt;i&gt;<img`) != 2 {
			t.Errorf("%s: expected four emoji and two escaped tags, got %d and %d", path, strings.Count(body, image), strings.Count(body, `&lt;i&gt;<img`))
		}
		for _, unchanged := range []string{`<code>:wave:</code>`, `<pre>:wave:</pre>`, `&lt;b&gt; :unknown:`, `href="https://example.org/:wave:"`} {
			if !strings.Contains(body, unchanged) {
				t.Errorf("%s lost %q", path, unchanged)
			}
		}
	}
	edit := ada.request("/rooms/1/messages/1/edit", nil, nil)
	expect(t, edit, 200, "")
	if strings.Contains(edit.Body.String(), image) || !strings.Contains(edit.Body.String(), "<strong>:wave:</strong>") {
		t.Fatal("editing replaced shortcode")
	}
	_, err = user.Post(ctx, db, 1, chat.Post{Body: "<p>:wa<strong>ve:</strong> 🎉</p>", Rich: true})
	check(t, err)
	single := ada.request("/rooms/1/messages/3", nil, nil)
	expect(t, single, 200, "")
	if !strings.Contains(single.Body.String(), `class="prose emoji-only"`) {
		t.Fatal("shortcode split by formatting lost its plain text classification")
	}
	check(t, user.RemoveEmoji(ctx, db, 1))
	body := ada.request("/rooms/1", nil, nil).Body.String()
	if strings.Contains(body, image) || strings.Contains(body, "emoji-only") || !strings.Contains(body, "<strong>:wave:</strong>") {
		t.Fatal("stale catalog after removal")
	}
}

func TestCustomEmojiSuggestions(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, _ := installed(t, db)
	const path = "/autocompletable/custom_emojis?filter="
	expect(t, newBrowser(web.Routes(db)).request(path, nil, nil), 302, "/session/new")
	_, err := db.Exec(t.Context(), `INSERT INTO custom_emojis(name,image,content_type)
 SELECT name,'x'::bytea,'image/png' FROM (VALUES('basecamp'),('camp_fire'),('camp'),('campfire')) AS t(name)
 UNION ALL SELECT 'wave'||i,'x'::bytea,'image/png' FROM generate_series(1,21) i`)
	check(t, err)
	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{"CAMP", []string{"camp", "camp_fire", "campfire", "basecamp"}},
		{"_", []string{"camp_fire"}}, {"%", nil}, {"%00", nil}, {"\xff", nil}, {"camPfire", []string{"campfire"}},
	} {
		res := ada.request(path+url.QueryEscape(tc.filter), nil, nil)
		expect(t, res, 200, "")
		body := res.Body.String()
		if strings.Count(body, `role="option"`) != len(tc.want) {
			t.Fatalf("%q got %s", tc.filter, body)
		}
		for _, name := range tc.want {
			var ok bool
			_, body, ok = strings.Cut(body, `alt=":`+name+`:"`)
			if !ok {
				t.Fatalf("missing or out of order %s", name)
			}
		}
	}
	if n := strings.Count(ada.request(path, nil, nil).Body.String(), `role="option"`); n != 20 {
		t.Fatal(n)
	}
}
