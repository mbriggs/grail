package web_test

import (
	"bytes"
	"image"
	"image/png"
	"net/url"
	"os"
	"testing"

	"golang.org/x/image/webp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAvatarVariants(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	photo := profileAvatar(t, client)
	expectInitials(t, client, photo)
	fields := func() url.Values {
		return url.Values{"_method": {"PATCH"}, "authenticity_token": {client.GetToken(path)}}
	}
	upload := func(data []byte) {
		t.Helper()
		values := fields()
		values.Set("user[avatar_width]", "1")
		values.Set("user[avatar_height]", "1")
		client.Do(webtest.Multipart(t, path, values, webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: data}), 302)
	}
	oversized, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{bitmap(t), oversized} {
		upload(invalid)
		expectInitials(t, client, photo)
		if n, countErr := accounts.Avatars.Count(t.Context(), records); countErr != nil || n != 0 {
			t.Fatal(n, countErr)
		}
	}
	var source bytes.Buffer
	if encodeErr := png.Encode(&source, image.NewGray(image.Rect(0, 0, 1024, 512))); encodeErr != nil {
		t.Fatal(encodeErr)
	}
	upload(source.Bytes())
	current := profileAvatar(t, client)
	if current == photo {
		t.Fatal("upload did not change the portrait URL")
	}
	saved := client.Get(current, 200).Body.Bytes()
	upload([]byte("incomplete"))
	if profileAvatar(t, client) != current || !bytes.Equal(client.Get(current, 200).Body.Bytes(), saved) {
		t.Fatal("failed replacement changed the portrait")
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(saved))
	if err != nil || cfg.Width != 512 || cfg.Height != 256 {
		t.Fatal(cfg, err)
	}

	// Only replacement uploads should be validated during an unrelated edit.
	if _, execErr := db.ExecContext(t.Context(), "UPDATE avatars SET data=? WHERE user_id=1", oversized); execErr != nil {
		t.Fatal(execErr)
	}
	edit := fields()
	edit.Set("user[name]", "Ada Lovelace")
	client.Post(path, edit, 302)
	user, err := accounts.Users.Find(t.Context(), records, 1)
	if err != nil || user.Name != "Ada Lovelace" {
		t.Fatal(user.Name, err)
	}
}
