package domain

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

func LogoImage(ctx context.Context, db *sql.DB, small bool) ([]byte, error) {
	column := Logos.Large
	if small {
		column = Logos.Small
	}
	return sqlite.Pick(ctx, db, column.SelectFrom(Logos.Query()))
}

var ErrLogo = errors.New("Logo is too large or can't be read")

// Publish both PNGs in one statement. Do all decoding before taking the writer lock.
func SetLogo(ctx context.Context, db *sql.DB, actor int64, data []byte) error {
	large := storage.Thumbnail(data, 512, 512)
	if large == nil {
		return ErrLogo
	}
	small := storage.Thumbnail(large, 192, 192)
	if small == nil {
		return ErrLogo
	}
	digest := sha256.Sum256(large)
	return accountChange(db.ExecContext(ctx, `INSERT INTO logos(account_id,version,large,small)
 SELECT 1,?,?,? WHERE EXISTS(SELECT 1 FROM users WHERE id=? AND status='active' AND role='administrator')
 ON CONFLICT(account_id) DO UPDATE SET version=excluded.version,large=excluded.large,small=excluded.small`,
		hex.EncodeToString(digest[:]), large, small, actor))
}

func RemoveLogo(ctx context.Context, db *sql.DB, actor int64) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		_, err := Logos.Where(Logos.AccountID.Eq(1)).DeleteAll(ctx, tx)
		return err
	})
}
