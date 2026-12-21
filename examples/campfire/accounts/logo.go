package accounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const LogoLimit = 1 << 20

func (b Branding) LogoPath() string {
	return paths.LogoPath + "?v=" + url.QueryEscape(b.LogoVersion)
}

func (b Branding) SmallLogoPath() string {
	return paths.LogoPath + "?size=small&v=" + url.QueryEscape(b.LogoVersion)
}

func LogoImage(ctx context.Context, db *sql.DB, small bool) ([]byte, error) {
	column := Logos.Large
	if small {
		column = Logos.Small
	}
	return record.Pick(ctx, sqlite.Wrap(db), column.SelectFrom(Logos))
}

const ErrLogo validationMessage = "Logo is too large or can't be read"

// SetLogo decodes the image before taking the writer lock and publishes both
// PNGs in one statement.
func SetLogo(ctx context.Context, db *sql.DB, actor int64, data []byte) error {
	source, err := storage.DecodeImage(data)
	if err != nil {
		return ErrLogo
	}
	large := source.Thumbnail(512, 512)
	small := source.Thumbnail(192, 192)
	if large == nil || small == nil {
		return ErrLogo
	}
	// The URLs share a version, but either resize can change independently.
	digest := sha256.New()
	digest.Write(large)
	digest.Write(small)
	return accountChange(upsertLogo(ctx, sqlite.Wrap(db), hex.EncodeToString(digest.Sum(nil)), large, small, actor))
}

func RemoveLogo(ctx context.Context, db *sql.DB, actor int64) error {
	return Administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		_, err := Logos.Where(Logos.AccountID.Eq(1)).DeleteAll(ctx, tx)
		return err
	})
}
