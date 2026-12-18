package accounts

import (
	"context"
	"database/sql"
	"fmt"
	"hash/crc32"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

const avatarPurpose = "user/avatar"

// Preload only version metadata. A room may contain hundreds of reactions
// by the same people, each with a 512px image.
const AvatarFields = "k.secret, aphoto.version"
const AvatarJoins = " LEFT JOIN mention_keys k ON k.account_id=1 LEFT JOIN avatars aphoto ON aphoto.user_id=u.id "

type AvatarLink struct {
	Secret  []byte
	Version sql.NullInt64
}

func (a AvatarLink) Path(id int64, name string) (string, error) {
	v, err := signed.New[int64](avatarPurpose, a.Secret)
	if err != nil {
		return "", err
	}
	token, err := v.SignURL(id, time.Time{})
	if err != nil {
		return "", err
	}
	if a.Version.Valid {
		return fmt.Sprintf("/users/%s/avatar?v=p%x", token, a.Version.Int64), nil
	}
	return fmt.Sprintf("/users/%s/avatar?v=i%x", token, crc32.ChecksumIEEE([]byte(name))), nil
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
	return sqlite.Pick(ctx, db, MentionKeys.Secret.SelectFrom(MentionKeys.Where(MentionKeys.AccountID.Eq(1)).Query()))
}
