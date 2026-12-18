package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"golang.org/x/crypto/bcrypt"
)

var ErrForbidden = errors.New("operation forbidden")
var ErrUnauthorized = errors.New("invalid credentials")

func TokenDigest(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

// NormalizeEmail supplies the same identity for writes, sign-in and resets.
// Validate the original bytes before lowercasing can replace malformed UTF-8.
func NormalizeEmail(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", errors.New("invalid email address")
	}
	return strings.ToLower(strings.TrimSpace(raw)), nil
}

func (u User) Email() string {
	if u.EmailAddress == nil {
		return ""
	}
	return *u.EmailAddress
}

func optionalEmail(address string) *string {
	if address == "" {
		return nil
	}
	return &address
}

func activePeople() sqlite.Relation[User] {
	return Users.Where(Users.Status.Eq("active"), Users.Role.Ne("bot"))
}

func SignIn(ctx context.Context, db *sql.DB, email, password, previous string) (string, error) {
	if password == "" || len(password) > 72 {
		return "", ErrUnauthorized
	}
	address, err := NormalizeEmail(email)
	if err != nil {
		return "", ErrUnauthorized
	}
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if errors.Is(err, sql.ErrNoRows) {
		// Do the expensive step even for an unknown email address.
		if _, err := bcrypt.GenerateFromPassword([]byte("missing"), bcrypt.DefaultCost); err != nil {
			return "", err
		}
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(password)) != nil {
		return "", ErrUnauthorized
	}
	return startSession(ctx, db, user, previous)
}

// Check the same credentials again under the writer lock after bcrypt.
func startSession(ctx context.Context, db *sql.DB, user User, previous string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		return issueSession(ctx, tx, user, previous)
	})
}

func issueSession(ctx context.Context, tx *sqlite.Tx, user User, previous string) (string, error) {
	token := rand.Text()
	var id int64
	d, _ := ctx.Value(deviceKey{}).(device)
	now := time.Now()
	err := tx.QueryRowContext(ctx, `INSERT INTO sessions(user_id,token_digest,expires_at,ip_address,user_agent,last_active_at)
 SELECT id,$1,$2,$6,$7,$8 FROM users WHERE id=$3 AND email_address IS $4 AND password_digest=$5 AND status='active' AND role<>'bot'
 RETURNING user_id`, TokenDigest(token), now.Add(24*time.Hour).Unix(), user.ID, user.EmailAddress, user.PasswordDigest, d.address, d.agent, now.UnixMicro()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if previous != "" {
		if _, err := Sessions.Where(Sessions.TokenDigest.Eq(TokenDigest(previous))).DeleteAll(ctx, tx); err != nil {
			return "", err
		}
	}
	return token, nil
}

// Viewer carries the account layout and authorization fields in the
// existing session read. Socket and write checks only need the user ID.
type Viewer struct {
	ViewerName     string
	UserID         int64
	Administrator  bool
	CanCreateRooms bool
	StylesVersion  string
}

func CurrentViewer(ctx context.Context, db *sql.DB, token string) (Viewer, error) {
	return currentViewer(ctx, db, token, time.Now())
}

type sessionDB interface {
	sqlite.DB
	sqlite.Execer
}

func currentViewer(ctx context.Context, db sessionDB, token string, now time.Time) (Viewer, error) {
	var v Viewer
	var last int64
	read := func() error {
		return resume(ctx, db, token, "user_id,users.name,role='administrator',"+canCreateRooms+","+stylesVersion+",last_active_at", nil,
			&v.UserID, &v.ViewerName, &v.Administrator, &v.CanCreateRooms, &v.StylesVersion, &last)
	}
	if err := read(); err != nil {
		return Viewer{}, err
	}
	d, browser := ctx.Value(deviceKey{}).(device)
	if !browser || last >= now.Add(-time.Hour).UnixMicro() {
		return v, nil
	}

	// Only the first request observing this timestamp can change the device.
	// Recheck access after waiting for the writer, even if another request won.
	_, err := db.ExecContext(ctx, `UPDATE sessions SET last_active_at=?,ip_address=?,user_agent=?
 WHERE token_digest=? AND last_active_at=? AND expires_at>unixepoch()
 AND EXISTS (SELECT 1 FROM users WHERE id=sessions.user_id AND status='active' AND role<>'bot')`,
		now.UnixMicro(), d.address, d.agent, TokenDigest(token), last)
	if err != nil {
		return Viewer{}, err
	}
	if err := read(); err != nil {
		return Viewer{}, err
	}
	return v, nil
}

func Resume(ctx context.Context, db sqlite.DB, token string) (int64, error) {
	var id int64
	err := resume(ctx, db, token, "user_id", nil, &id)
	return id, err
}

// A RoomSession belongs to one subscription. The first successful check
// pins its membership, so leaving and rejoining requires a new subscription.
type RoomSession struct {
	Token          string
	UserID, RoomID int64
	once           sync.Once
	accessID       string
}

// Member reads the socket owner, current name and membership in one snapshot.
// A lost session closes the connection. A lost room revokes only its channel.
func (s *RoomSession) Member(ctx context.Context, db sqlite.DB) (string, error) {
	var id int64
	var name string
	var access sql.NullString
	err := resume(ctx, db, s.Token, "user_id, name, (SELECT access_id FROM memberships WHERE user_id=sessions.user_id AND room_id=?)", []any{s.RoomID}, &id, &name, &access)
	if err != nil {
		return "", err
	}
	if id != s.UserID {
		return "", ErrUnauthorized
	}
	if !access.Valid {
		return "", sql.ErrNoRows
	}
	s.once.Do(func() { s.accessID = access.String })
	if s.accessID != access.String {
		return "", sql.ErrNoRows
	}
	return name, nil
}

func resume(ctx context.Context, db sqlite.DB, token, fields string, args []any, dst ...any) error {
	if token == "" {
		return ErrUnauthorized
	}
	err := sqlite.ScanRow(ctx, db, "SELECT "+fields+` FROM sessions JOIN users ON users.id=sessions.user_id
 WHERE token_digest=? AND expires_at>? AND status='active' AND role<>'bot'`, append(args, TokenDigest(token), time.Now().Unix()), dst...)
	if report.IsOnly(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	return err
}

func SignOut(ctx context.Context, db *sql.DB, token, endpoint string) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		var user int64
		err := tx.QueryRowContext(ctx, "DELETE FROM sessions WHERE token_digest=? RETURNING user_id", TokenDigest(token)).Scan(&user)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if endpoint != "" {
			if _, err := PushSubscriptions.Where(PushSubscriptions.UserID.Eq(user), PushSubscriptions.Endpoint.Eq(endpoint)).DeleteAll(ctx, tx); err != nil {
				return err
			}
		}
		return sqlite.AfterCommit(tx, func() { disconnect(ctx, db, user) })
	})
}

func signOutAll(ctx context.Context, tx *sqlite.Tx, user int64) error {
	if _, err := Sessions.Where(Sessions.UserID.Eq(user)).DeleteAll(ctx, tx); err != nil {
		return err
	}
	_, err := PushSubscriptions.Where(PushSubscriptions.UserID.Eq(user)).DeleteAll(ctx, tx)
	return err
}

func RemoteUser(id int64) actioncable.RemoteID {
	return actioncable.RemoteID(fmt.Sprintf("user:%d", id))
}

func revokeSessions(ctx context.Context, db *sql.DB, tx *sqlite.Tx, user int64) error {
	if err := signOutAll(ctx, tx, user); err != nil {
		return err
	}
	return sqlite.AfterCommit(tx, func() { disconnect(ctx, db, user) })
}

// Session revocation is durable even if the realtime service is down.
// Open sockets also check the session on heartbeats and before delivery.
func disconnect(ctx context.Context, db *sql.DB, user int64) {
	delivery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := RemoteUser(user).Disconnect(delivery, cable.SQLite{DB: db}, true); err != nil {
		report.Send(delivery, err, report.Options{Source: "session.disconnect"})
	}
}

const canCreateRooms = "(role='administrator' OR EXISTS (SELECT 1 FROM accounts WHERE id=1 AND NOT restrict_room_creation))"

// CheckRoomCreation reuses the viewer policy while the caller holds the writer.
func CheckRoomCreation(ctx context.Context, tx *sqlite.Tx, user int64) error {
	var allowed bool
	if err := sqlite.ScanRow(ctx, tx, "SELECT "+canCreateRooms+" FROM users WHERE id=? AND status='active' AND role<>'bot'", []any{user}, &allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func ActiveRole(ctx context.Context, db sqlite.DB, user int64) (string, error) {
	person := activePeople().Where(Users.ID.Eq(user))
	return sqlite.Pick(ctx, db, Users.Role.SelectFrom(person.Query()))
}

func CanAddEmoji(ctx context.Context, db sqlite.DB, actor int64) (bool, error) {
	var allowed bool
	err := sqlite.ScanRow(ctx, db, `SELECT EXISTS (SELECT 1 FROM users
 WHERE id=? AND status='active' AND role<>'bot'
 AND (role='administrator' OR NOT restrict_custom_emoji_to_administrators))
 FROM accounts WHERE id=1`, []any{actor}, &allowed)
	return allowed, err
}

// ActiveUsers includes bots but excludes banned and deactivated members.
func ActiveUsers() (arel.Select[*User], arel.Field[*User, int64]) {
	return Users.Where(Users.Status.Eq("active")).As("viewer").Query(), Users.ID
}
