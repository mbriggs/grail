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

	//grail:ignore domain-dependency RemoteID publishes session revocation in the account transaction.
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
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

func activePeople() record.Collection[User] {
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
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, sqlite.Wrap(db))
	if errors.Is(err, sql.ErrNoRows) {
		// Do the expensive step even for an unknown email address.
		if _, generateFromPasswordErr := bcrypt.GenerateFromPassword([]byte("missing"), bcrypt.DefaultCost); generateFromPasswordErr != nil {
			return "", generateFromPasswordErr
		}
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(password)) != nil {
		return "", ErrUnauthorized
	}
	return startSession(ctx, db, *user, previous)
}

// Check the same credentials again under the writer lock after bcrypt.
func startSession(ctx context.Context, db *sql.DB, user User, previous string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		return issueSession(ctx, tx, user, previous)
	})
}

func issueSession(ctx context.Context, tx *sqlite.Tx, user User, previous string) (string, error) {
	token := rand.Text()
	d, _ := ctx.Value(deviceKey{}).(device)
	now := time.Now()
	_, err := createSession(ctx, tx, TokenDigest(token), now.Add(24*time.Hour).Unix(), user.ID, user.EmailAddress, user.PasswordDigest, d.address, d.agent, now.UnixMicro())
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
	Branding
	ViewerName     string
	UserID         int64
	Administrator  bool
	CanCreateRooms bool
}

func CurrentViewer(ctx context.Context, db *sql.DB, token string) (Viewer, error) {
	return currentViewer(ctx, sqlite.Wrap(db), token, time.Now())
}

func currentViewer(ctx context.Context, db record.DB, token string, now time.Time) (Viewer, error) {
	if token == "" {
		return Viewer{}, ErrUnauthorized
	}
	digest := TokenDigest(token)
	var v Viewer
	var last int64
	read := func() error {
		row, err := sessionViewer(ctx, db, digest, time.Now().Unix())
		if err != nil {
			return sessionError(err)
		}
		v = Viewer{ViewerName: row.Name, UserID: row.UserID, Administrator: row.Administrator, CanCreateRooms: row.CanCreateRooms, Branding: Branding{LogoVersion: row.LogoVersion, StylesVersion: row.StylesVersion}}
		last = row.LastActiveAt
		return nil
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
	err := markSessionActive(ctx, db, now.UnixMicro(), d.address, d.agent, TokenDigest(token), last)
	if err != nil {
		return Viewer{}, err
	}
	if err := read(); err != nil {
		return Viewer{}, err
	}
	return v, nil
}

func Resume(ctx context.Context, db record.DB, token string) (int64, error) {
	if token == "" {
		return 0, ErrUnauthorized
	}
	id, err := sessionOwner(ctx, db, TokenDigest(token), time.Now().Unix())
	return id, sessionError(err)
}

// A RoomSession belongs to one subscription. The first successful check
// pins its membership, so leaving and rejoining requires a new subscription.
type RoomSession struct {
	Token          string
	accessID       string
	UserID, RoomID int64
	once           sync.Once
}

// Member reads the socket owner, current name and membership in one snapshot.
// A lost session closes the connection. A lost room revokes only its channel.
func (s *RoomSession) Member(ctx context.Context, db record.DB) (string, error) {
	if s.Token == "" {
		return "", ErrUnauthorized
	}
	row, err := sessionMember(ctx, db, TokenDigest(s.Token), time.Now().Unix(), s.RoomID)
	if err != nil {
		return "", sessionError(err)
	}
	if row.UserID != s.UserID {
		return "", ErrUnauthorized
	}
	if row.AccessID == nil {
		return "", sql.ErrNoRows
	}
	s.once.Do(func() { s.accessID = *row.AccessID })
	if s.accessID != *row.AccessID {
		return "", sql.ErrNoRows
	}
	return row.Name, nil
}

func sessionError(err error) error {
	if report.IsOnly(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	return err
}

func SignOut(ctx context.Context, db *sql.DB, token, endpoint string) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		user, err := deleteSession(ctx, tx, TokenDigest(token))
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
	if err := RemoteUser(user).Disconnect(delivery, cable.SQLite{DB: sqlite.Wrap(db)}, true); err != nil {
		report.Send(delivery, err, report.Options{Source: "session.disconnect"})
	}
}

// CheckRoomCreation reuses the viewer policy while the caller holds the writer.
func CheckRoomCreation(ctx context.Context, tx *sqlite.Tx, user int64) error {
	allowed, err := roomCreationAllowed(ctx, tx, user)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func CanAddEmoji(ctx context.Context, db record.DB, actor int64) (bool, error) {
	return emojiAllowed(ctx, db, actor)
}

// ActiveUsers includes bots but excludes banned and deactivated members.
func ActiveUsers() (arel.Select[*User], arel.Field[*User, int64]) {
	return arel.Query(Users.Where(Users.Status.Eq("active")).As("viewer")), arel.ColumnOf(Users.ID)
}
