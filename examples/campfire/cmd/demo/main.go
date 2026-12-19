// Command demo creates disposable Campfire data and posts to its rooms.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	random "math/rand/v2"
	"os"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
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
		room := flags.Int64("room", 0, "room ID")
		count := flags.Int("count", 20, "messages to post")
		interval := flags.Duration("interval", 0, "pause between messages")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *room < 1 || *count < 1 || *interval < 0 {
			return errors.New("expected a room ID, positive count and nonnegative interval")
		}
		return post(ctx, *room, *count, *interval)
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

func populate(ctx context.Context, users, rooms, messages int, password string) error {
	path, err := demoPath()
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	runner := migrate.Runner{SQLitePath: path, Environment: "development", Sources: []fs.FS{database.Migrations}}
	if err := runner.Migrate(ctx); err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Demo Admin", Email: "admin@example.test", Password: password}); err != nil {
		return err
	}
	if err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions"); err != nil {
			return err
		}
		return history(ctx, tx, users, rooms, messages)
	}); err != nil {
		return err
	}
	if err := chat.ReindexMessages(ctx, db); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO grail_metadata(key,value) VALUES ('campfire_demo','ready')")
	return err
}

// First run already made the administrator, All Talk and its first membership.
// Load history without announcing thousands of old posts to subscribers.
func history(ctx context.Context, tx *sqlite.Tx, users, rooms, messages int) error {
	const series = `WITH RECURSIVE series(n) AS (SELECT 1 WHERE ?1>0 UNION ALL SELECT n+1 FROM series WHERE n<?1) `
	if _, err := tx.ExecContext(ctx, series+`INSERT INTO users(name,email_address,password_digest)
 SELECT 'Reader '||n, 'reader'||n||'@example.test', (SELECT password_digest FROM users WHERE id=1) FROM series`, users-1); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, series+`INSERT INTO rooms(name,type,creator_id)
 SELECT 'Room '||(n+1), 'Rooms::Open', 1 FROM series`, rooms-1); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memberships(room_id,user_id)
 SELECT rooms.id,users.id FROM rooms CROSS JOIN users WHERE rooms.id<>1 OR users.id<>1`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, series+`INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT rooms.id, 1+(n-1)%?2, 'Message '||n||' in '||rooms.name, 'demo-'||rooms.id||'-'||n, ?3+n
 FROM rooms CROSS JOIN series ORDER BY rooms.id,n`, messages, users, time.Now().UnixMicro()-int64(messages))
	return err
}

func post(ctx context.Context, room int64, count int, interval time.Duration) error {
	path, err := demoPath()
	if err != nil {
		return err
	}
	path, err = migrate.CheckedSQLitePath(ctx, path, database.Migrations)
	if err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	var ready bool
	if err := db.QueryRowContext(ctx, `SELECT count(*)=2 FROM grail_metadata
 WHERE (key='environment' AND value='development') OR (key='campfire_demo' AND value='ready')`).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("expected a development database created by demo populate")
	}
	members := chat.Memberships.Where(chat.Memberships.RoomID.Eq(room))
	people := accounts.Users.Where(accounts.Users.Status.Eq("active"), accounts.Users.Role.Ne("bot"),
		accounts.Users.ID.InQuery(chat.Memberships.UserID.SelectFrom(members)))
	users, err := sqlite.Pluck(ctx, db, accounts.Users.ID.SelectFrom(people))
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
		user := users[random.IntN(len(users))]
		draft := chat.Draft{Body: fmt.Sprintf("%04d Live message", n)}
		if _, err := draft.Publish(ctx, db, room, user, render); err != nil {
			return err
		}
	}
	return nil
}
