package accounts

import (
	"context"
	"database/sql"
	"fmt"
	"hash/crc32"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/webp"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

const avatarPurpose = "user/avatar"

// AvatarLimit bounds the original upload or download, before decoding.
const AvatarLimit = 1 << 20

// PrepareAvatar returns a WebP portrait or nil for an unusable source.
func PrepareAvatar(ctx context.Context, data []byte) ([]byte, error) {
	if len(data) > AvatarLimit {
		return nil, nil
	}
	return webp.Thumbnail(ctx, data, 512, 512)
}

// AvatarFields projects the two AvatarLink fields for the user aliased as u.
// Fetch only the version, even when a room shows hundreds of portraits.
const AvatarFields = `(SELECT secret FROM mention_keys WHERE account_id=1),
 (SELECT version FROM avatars WHERE user_id=u.id)`

type AvatarLink struct {
	Secret  []byte
	Version sql.NullInt64
}

func (a AvatarLink) Path(id int64, name string) (string, error) {
	paths, err := NewAvatarPaths(a.Secret)
	if err != nil {
		return "", err
	}
	return paths.Path(id, name, a.Version)
}

// AvatarPaths signs a directory with a single verifier, without reading image bytes.
type AvatarPaths struct{ verifier *signed.Verifier[int64] }

func NewAvatarPaths(key []byte) (AvatarPaths, error) {
	v, err := signed.New[int64](avatarPurpose, key)
	return AvatarPaths{v}, err
}

func (p AvatarPaths) Path(id int64, name string, version sql.NullInt64) (string, error) {
	token, err := p.verifier.SignURL(id, time.Time{})
	if err != nil {
		return "", err
	}
	if version.Valid {
		return fmt.Sprintf("%s?v=p%x", paths.AvatarPath(token), version.Int64), nil
	}
	return fmt.Sprintf("%s?v=i%x", paths.AvatarPath(token), crc32.ChecksumIEEE([]byte(name))), nil
}

type Portrait struct {
	ID   int64
	Name string
	Bot  bool
	Data []byte
}

func PortraitFor(ctx context.Context, db sqlite.DB, token string) (Portrait, error) {
	key, err := SigningSecret(ctx, db)
	if err != nil {
		return Portrait{}, err
	}
	v, err := signed.New[int64](avatarPurpose, key)
	if err != nil {
		return Portrait{}, err
	}
	id, err := v.Verify(token)
	if err != nil {
		return Portrait{}, sql.ErrNoRows
	}
	p := Portrait{ID: id}
	err = sqlite.ScanRow(ctx, db, `SELECT u.name,u.role='bot',a.data FROM users u
 LEFT JOIN avatars a ON a.user_id=u.id WHERE u.id=?`, []any{id}, &p.Name, &p.Bot, &p.Data)
	return p, err
}

func SigningSecret(ctx context.Context, db sqlite.DB) ([]byte, error) {
	return sqlite.Pick(ctx, db, MentionKeys.Secret.SelectFrom(MentionKeys.Where(MentionKeys.AccountID.Eq(1))))
}
