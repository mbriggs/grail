package accounts

import (
	"context"
	"database/sql"
	"fmt"
	"hash/crc32"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/webp"
	"github.com/mbriggs/grail/record"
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

// AvatarPath signs one portrait URL with the key and version read alongside
// the person. Use AvatarPaths when an operation already holds the key.
func AvatarPath(secret []byte, version *int64, id int64, name string) (string, error) {
	paths, err := NewAvatarPaths(secret)
	if err != nil {
		return "", err
	}
	return paths.Path(id, name, version)
}

// AvatarPaths signs a directory with a single verifier, without reading image bytes.
type AvatarPaths struct{ verifier *signed.Verifier[int64] }

func NewAvatarPaths(key []byte) (AvatarPaths, error) {
	v, err := signed.New[int64](avatarPurpose, key)
	return AvatarPaths{v}, err
}

func (p AvatarPaths) Path(id int64, name string, version *int64) (string, error) {
	token, err := p.verifier.SignURL(id, time.Time{})
	if err != nil {
		return "", err
	}
	if version != nil {
		return fmt.Sprintf("%s?v=p%x", paths.AvatarPath(token), *version), nil
	}
	return fmt.Sprintf("%s?v=i%x", paths.AvatarPath(token), crc32.ChecksumIEEE([]byte(name))), nil
}

type Portrait struct {
	Name string
	Data []byte
	ID   int64
	Bot  bool
}

func PortraitFor(ctx context.Context, db record.DB, token string) (Portrait, error) {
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
	return readPortrait(ctx, db, id)
}

func SigningSecret(ctx context.Context, db record.DB) ([]byte, error) {
	return record.Pick(ctx, db, MentionKeys.Secret.SelectFrom(MentionKeys.Where(MentionKeys.AccountID.Eq(1))))
}
