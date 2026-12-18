// Package testdata prepares offline Campfire import fixtures.
package testdata

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"io/fs"
	"testing"
)

//go:embed discord_export.zip
var discord []byte

func AvatarPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Exercise Windows-style bundled asset paths in the worker without
// making live requests to the Discord CDN.
func BundledDiscord(t *testing.T) []byte {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(discord), int64(len(discord)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	add := func(name string, data []byte) {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range archive.File {
		if f.FileInfo().IsDir() {
			continue
		}
		data, err := fs.ReadFile(archive, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		data = bytes.ReplaceAll(data, []byte("https://cdn.discordapp.com/avatars/"), []byte(`general.json_Files\\`))
		add(f.Name, data)
	}
	add("general.json_Files/1/a.png", AvatarPNG(t))
	add("general.json_Files/2/b.png", AvatarPNG(t))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
