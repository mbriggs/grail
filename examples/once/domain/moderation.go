package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

type deviceKey struct{}
type device struct{ address, agent string }

// Retain only public addresses. Private networks can share an address.
func WithDevice(ctx context.Context, address, agent string) context.Context {
	d := device{address: publicAddress(address), agent: strings.ToValidUTF8(strings.ReplaceAll(agent, "\x00", ""), "")}
	return context.WithValue(ctx, deviceKey{}, d)
}

func publicAddress(address string) string {
	ip, _ := netip.ParseAddr(address)
	ip = ip.Unmap()
	if ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.Zone() == "" {
		return ip.String()
	}
	return ""
}

func AddressBlocked(ctx context.Context, db sqlite.DB) (bool, error) {
	d, _ := ctx.Value(deviceKey{}).(device)
	if d.address == "" {
		return false, nil
	}
	return Bans.Where(Bans.IPAddress.Eq(d.address)).Exists(ctx, db)
}

type bannedContent struct{ User, Through int64 }

const removals sqlitejob.Queue[bannedContent] = "users.remove_banned_content"

// SetBan serializes the administrator check, session revocation and cleanup
// boundary with message writes. A later unban never restores old sessions.
func SetBan(ctx context.Context, db *sql.DB, actor, user int64, ban bool) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		if actor == user {
			return ErrForbidden
		}
		target := Users.Where(Users.ID.Eq(user), Users.Status.Ne("deactivated"), Users.Role.Ne("bot"))
		status := "active"
		if ban {
			status = "banned"
		}
		n, err := target.UpdateAll(ctx, tx, Users.Status.Set(status))
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if !ban {
			_, err := Bans.Where(Bans.UserID.Eq(user)).DeleteAll(ctx, tx)
			return err
		}
		if err := banSessions(ctx, tx, user); err != nil {
			return err
		}
		if err := RemoteUser(user).Disconnect(ctx, cable.SQLite{DB: tx}, false); err != nil {
			return err
		}
		task := bannedContent{User: user}
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM messages WHERE creator_id=?", user).Scan(&task.Through); err != nil {
			return err
		}
		return removals.Enqueue(ctx, tx, task)
	})
}

// Recheck stored addresses as well as incoming requests. Revoke all sessions
// even if none has a public address. Push subscriptions survive an unban.
func banSessions(ctx context.Context, tx *sqlite.Tx, user int64) error {
	addresses, err := sqlite.Collect(ctx, tx, "DELETE FROM sessions WHERE user_id=? RETURNING ip_address", []any{user}, func(row sqlite.Row) (string, error) {
		var address string
		err := row.Scan(&address)
		return publicAddress(address), err
	})
	if err != nil || len(addresses) == 0 {
		return err
	}
	data, err := json.Marshal(addresses)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bans(user_id,ip_address)
 SELECT ?,value FROM json_each(?) WHERE value<>''
 ON CONFLICT DO NOTHING`, user, string(data))
	return err
}

// BannedContent deletes one page per transaction. A later page, the
// broadcasts and acknowledgement commit together with the deletions.
func BannedContent(db *sql.DB, render func(Post) ([]byte, error)) job.Poll {
	return removals.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, _ int64, task bannedContent) error {
		const limit = 50
		rows, err := tx.QueryContext(ctx, `DELETE FROM messages WHERE id IN (
 SELECT id FROM messages WHERE creator_id=? AND id<=? ORDER BY id LIMIT ?)
 RETURNING id, room_id`, task.User, task.Through, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		var changes []cable.Broadcast
		for rows.Next() {
			var post Post
			if err := rows.Scan(&post.ID, &post.RoomID); err != nil {
				return err
			}
			payload, err := render(post)
			if err != nil {
				return err
			}
			changes = append(changes, cable.Broadcast{Topic: Topic(post.RoomID), Payload: payload})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := (cable.SQLite{DB: tx}).BroadcastBatch(ctx, changes); err != nil {
			return err
		}
		if len(changes) == limit {
			return removals.Enqueue(ctx, tx, task)
		}
		return nil
	})
}

// Check privileges inside the same transaction as the change. Concurrent
// demotions must leave at least one active administrator.
func administer(ctx context.Context, db *sql.DB, actor int64, change func(*sqlite.Tx) error) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		admins := activePeople().Where(Users.Role.Eq("administrator"))
		authorized, err := admins.Where(Users.ID.Eq(actor)).Exists(ctx, tx)
		if err != nil {
			return err
		}
		if !authorized {
			return ErrForbidden
		}
		if err := change(tx); err != nil {
			return err
		}
		remain, err := admins.Exists(ctx, tx)
		if err == nil && !remain {
			return ErrForbidden
		}
		return err
	})
}

func ChangeRole(ctx context.Context, db *sql.DB, actor, user int64, role string) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		if role != "member" && role != "administrator" {
			return ErrForbidden
		}
		n, err := activePeople().Where(Users.ID.Eq(user)).UpdateAll(ctx, tx, Users.Role.Set(role))
		if err == nil && n == 0 {
			return sql.ErrNoRows
		}
		return err
	})
}

func Deactivate(ctx context.Context, db *sql.DB, actor, user int64) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		person, err := activePeople().Where(Users.ID.Eq(user)).First(ctx, tx)
		if err != nil {
			return err
		}
		return deactivate(ctx, tx, person)
	})
}

func deactivate(ctx context.Context, tx *sqlite.Tx, person User) error {
	user := person.ID
	if err := signOutAll(ctx, tx, user); err != nil {
		return err
	}
	if err := RemoteUser(user).Disconnect(ctx, cable.SQLite{DB: tx}, false); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memberships WHERE user_id=? AND room_id IN
 (SELECT id FROM rooms WHERE type<>?)`, user, Direct); err != nil {
		return err
	}
	if err := ClearSearches(ctx, tx, user); err != nil {
		return err
	}
	person.Status = "deactivated"
	if person.EmailAddress != nil {
		person.EmailAddress = new(strings.Replace(person.Email(), "@", "-deactivated-"+rand.Text()+"@", 1))
	}
	_, err := Users.Save(ctx, tx, person)
	return err
}
