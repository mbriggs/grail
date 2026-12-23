package accounts

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

func TestSmallLogoVersion(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	// The 512px resize averages adjacent pairs. Moving the bright pixel
	// within one pair changes only the independently sampled 192px icon.
	upload := func(x int) Logo {
		t.Helper()
		img := image.NewGray(image.Rect(0, 0, 1024, 1))
		img.Pix[x] = 255
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		if err := SetLogo(ctx, records, 1, data.Bytes()); err != nil {
			t.Fatal(err)
		}
		logo, err := Logos.Find(ctx, records, 1)
		if err != nil {
			t.Fatal(err)
		}
		return logo
	}
	a, b := upload(2), upload(3)
	if !bytes.Equal(a.Large, b.Large) || bytes.Equal(a.Small, b.Small) {
		t.Fatal("expected only the small icon to change")
	}
	if a.Version == b.Version {
		t.Fatal("changed small icon kept its cached URL")
	}
}
