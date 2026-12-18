package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

type Profile struct {
	Name, Email, Bio, AvatarPath string
	Avatar                       bool
	Shared, Directs              []DirectoryEntry
}

func ProfileFor(ctx context.Context, db *sql.DB, user int64) (Profile, error) {
	var p Profile
	var avatar accounts.AvatarLink
	err := sqlite.ScanRow(ctx, db, `SELECT u.name,coalesce(u.email_address,''),u.bio,`+accounts.AvatarFields+
		` FROM users u`+accounts.AvatarJoins+` WHERE u.id=? AND u.status='active'`,
		[]any{user}, &p.Name, &p.Email, &p.Bio, &avatar.Secret, &avatar.Version)
	if err != nil {
		return Profile{}, err
	}
	p.Avatar = avatar.Version.Valid
	p.AvatarPath, err = avatar.Path(user, p.Name)
	if err != nil {
		return Profile{}, err
	}
	rooms, err := directory(ctx, db, user, " ORDER BY lower(r.name),r.id")
	if err != nil {
		return Profile{}, err
	}
	for _, room := range rooms {
		if room.Shared() {
			p.Shared = append(p.Shared, room)
		} else {
			p.Directs = append(p.Directs, room)
		}
	}
	return p, nil
}
