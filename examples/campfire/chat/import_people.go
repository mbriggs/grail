package chat

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record/sqlite"
)

// Use the source identity on retries, even after a local rename or
// change of address. Only Slack supplies an address for account matching.
func (h history) person(ctx context.Context, tx *sqlite.Tx, p imports.Person) (int64, error) {
	if p.ID == "" && !p.Bot {
		return h.creator, nil
	}
	key := h.plan.Source + "/user/" + p.ID
	if p.ID == "" {
		key = "slack/bot/" + p.Name
	}
	origin, err := ImportOrigins.Find(ctx, tx, key)
	if err == nil {
		return *origin.UserID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	user, err := accounts.ImportPerson(ctx, tx, h.plan.Source, p)
	if err != nil {
		return 0, err
	}
	_, err = ImportOrigins.Create(ctx, tx, ImportOrigins.KeyColumn.Set(key), ImportOrigins.UserID.Set(user.ID))
	return user.ID, err
}
