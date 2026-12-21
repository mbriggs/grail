// Command demo creates disposable Campfire data and posts to its rooms.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	random "math/rand/v2"
	"os"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("Campfire demo failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: demo populate|post [flags]")
	}
	flags := flag.NewFlagSet("demo "+args[0], flag.ContinueOnError)
	switch args[0] {
	case "populate":
		users := flags.Int("users", 10, "people including the administrator")
		rooms := flags.Int("rooms", 100, "open rooms including All Talk")
		messages := flags.Int("messages", 100, "messages per room")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *users < 1 || *rooms < 1 || *messages < 0 {
			return errors.New("expected positive user and room counts and a nonnegative message count")
		}
		password := rand.Text()
		if err := populate(ctx, *users, *rooms, *messages, password); err != nil {
			return err
		}
		fmt.Println("Sign in as admin@example.test with password", password)
		return nil
	case "post":
		return postCommand(ctx, flags, args[1:])

	default:
		return errors.New("usage: demo populate|post [flags]")
	}
}

func demoPath() (string, error) {
	path := os.Getenv("GRAIL_SQLITE_PATH")
	if os.Getenv("GRAIL_ENV") != "development" || path == "" {
		return "", errors.New("set GRAIL_ENV=development and GRAIL_SQLITE_PATH to a disposable file")
	}
	return path, nil
}

func populate(ctx context.Context, users, rooms, messages int, password string) (result error) {
	path, err := demoPath()
	if err != nil {
		return err
	}
	// #nosec G304 -- The operator selects a new disposable development database. O_EXCL refuses existing files.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if closeErr := file.Close(); closeErr != nil {
		return closeErr
	}
	runner := migrate.Runner{SQLitePath: path, Environment: "development", Sources: []fs.FS{database.Migrations}}
	if migrateErr := runner.Migrate(ctx); migrateErr != nil {
		return migrateErr
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Demo Admin", Email: "admin@example.test", Password: password}); err != nil {
		return err
	}
	if err := db.Transaction(ctx, func(tx record.Tx) error {
		if err := clearSessions(ctx, tx); err != nil {
			return err
		}
		return history(ctx, tx, users, rooms, messages)
	}); err != nil {
		return err
	}
	if err := chat.ReindexMessages(ctx, db); err != nil {
		return err
	}
	return markDemoReady(ctx, db)
}

// First run already made the administrator, All Talk and its first membership.
// Load history without announcing thousands of old posts to subscribers.
func history(ctx context.Context, tx record.Tx, users, rooms, messages int) error {
	if err := seedUsers(ctx, tx, users-1); err != nil {
		return err
	}
	if err := seedRooms(ctx, tx, rooms-1); err != nil {
		return err
	}
	if err := seedMemberships(ctx, tx); err != nil {
		return err
	}
	return seedMessages(ctx, tx, messages, users, time.Now().UnixMicro()-int64(messages))
}

func post(ctx context.Context, room int64, count int, interval time.Duration) (result error) {
	path, err := demoPath()
	if err != nil {
		return err
	}
	path, err = migrate.CheckedSQLitePath(ctx, path, "", database.Migrations)
	if err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	ready, err := demoReady(ctx, db)
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("expected a development database created by demo populate")
	}
	return postMessages(ctx, db, room, count, interval)
}
func postMessages(ctx context.Context, db record.DB, room int64, count int, interval time.Duration) error {
	members := chat.Memberships.Where(chat.Memberships.RoomID.Eq(room))
	people := accounts.Users.Where(accounts.Users.Status.Eq("active"), accounts.Users.Role.Ne("bot"),
		accounts.Users.ID.InQuery(chat.Memberships.UserID.SelectFrom(members)))
	users, err := record.Pluck(ctx, db, accounts.Users.ID.SelectFrom(people))
	if err != nil {
		return err
	}
	if len(users) == 0 {
		return errors.New("room has no active members")
	}
	render := web.LoadMessageStreams().Append
	for n := range count {
		if n > 0 && interval > 0 {
			select {
			case <-time.After(interval):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		// #nosec G404 -- Choose a synthetic speaker in a development database.
		user := users[random.IntN(len(users))]
		draft := chat.Draft{Body: fmt.Sprintf("%04d Live message", n)}
		if _, err := draft.Publish(ctx, events.Store{DB: db}, room, user, render); err != nil {
			return err
		}
	}
	return nil
}

func postCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	room := flags.Int64("room", 0, "room ID")
	count := flags.Int("count", 20, "messages to post")
	interval := flags.Duration("interval", 0, "pause between messages")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *room < 1 || *count < 1 || *interval < 0 {
		return errors.New("expected a room ID, positive count and nonnegative interval")
	}
	return post(ctx, *room, *count, *interval)
}
