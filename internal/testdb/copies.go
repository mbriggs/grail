package testdb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

// Applications' tests copy one migrated template and never use a database twice. A template
// gets its name once it's finished and refuses connections, so nothing changes it. Every
// process holds a lock on the template it uses. The server drops the lock when the process
// ends, however it ends, and then any other process may remove the template.

const (
	templatePrefix = "grail_template_"
	unfinished     = "_unfinished"
	templateFormat = "1" // Raise it if templates are made in another way.
	spareTemplates = 4   // For packages and branches with other migrations.
)

type applicationTemplate struct {
	err  error
	lock *pgx.Conn // Open for the life of the process.
	name string    // Empty if a copy would lack something.
	once sync.Once
}

var applicationTemplates sync.Map

// templateFor returns the template with these migrations, or nothing if each test must run
// them itself.
func templateFor(ctx context.Context, server *pgx.ConnConfig, base *url.URL, sources []fs.FS) (string, error) {
	key, err := sourcesKey(sources)
	if err != nil {
		return "", err
	}
	// The environment can choose the server and role too, and a test can change that.
	_, name := templateName(server, key)
	entry, _ := applicationTemplates.LoadOrStore(fmt.Sprint(server.Host, "\x00", server.Port, "\x00", name), new(applicationTemplate))
	tmpl := entry.(*applicationTemplate)
	tmpl.once.Do(func() {
		// It belongs to every test of the process, so it must outlive the first one's context.
		setup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		tmpl.err = tmpl.prepare(setup, server, base, key, sources)
	})
	return tmpl.name, tmpl.err
}

func (a *applicationTemplate) prepare(ctx context.Context, server *pgx.ConnConfig, base *url.URL, key string, sources []fs.FS) (err error) {
	conn, err := pgx.ConnectConfig(ctx, server)
	if err != nil {
		return err
	}
	defer func() {
		if a.name == "" || err != nil {
			err = errors.Join(err, closeAdmin(ctx, conn))
		}
	}()
	prefix, name := templateName(server, key)
	if _, err = conn.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", "build "+name); err != nil {
		return err
	}
	var finished bool
	if err = conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", name).Scan(&finished); err != nil {
		return err
	}
	if !finished {
		if finished, err = buildTemplate(ctx, conn, base, name, sources); err != nil || !finished {
			return err
		}
	}
	if _, err = conn.Exec(ctx, "SELECT pg_advisory_lock_shared(hashtextextended($1, 0))", "use "+name); err != nil {
		return err
	}
	if _, err = conn.Exec(ctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", "build "+name); err != nil {
		return err
	}
	if err = removeUnused(ctx, server, prefix, name); err != nil {
		return err
	}
	a.name, a.lock = name, conn
	return nil
}

// templateName also returns the start of the names that this one may replace. Advisory locks
// belong to one database, so only its own templates are safe to remove.
func templateName(config *pgx.ConnConfig, key string) (prefix, name string) {
	prefix = templatePrefix + digest(config.Database)[:8] + "_"
	// A role copies only its own databases. The connection's settings, such as a time zone,
	// can change what a migration does.
	return prefix, prefix + digest(templateFormat, key, config.User, fmt.Sprint(config.RuntimeParams))[:24]
}

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// A copy has everything in a database, but not the settings and grants of the database itself.
const copiesFully = `SELECT datacl IS NULL AND datconnlimit = -1 AND NOT EXISTS (SELECT FROM pg_db_role_setting WHERE setdatabase = d.oid)
FROM pg_database d WHERE datname = $1`

// buildTemplate reports false, and leaves nothing, if a copy would lack something.
func buildTemplate(ctx context.Context, conn *pgx.Conn, base *url.URL, name string, sources []fs.FS) (finished bool, err error) {
	building := name + unfinished
	ident := pgx.Identifier{building}.Sanitize()
	if _, err = conn.Exec(ctx, dropTemplate(building)); err != nil { // From an interrupted build.
		return false, err
	}
	if _, err = conn.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		return false, err
	}
	defer func() {
		if !finished {
			// Migrations that took too long have used up ctx.
			drop, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropWait)
			defer cancel()
			_, dropErr := conn.Exec(drop, dropTemplate(building))
			err = errors.Join(err, dropErr)
		}
	}()
	runner := migrate.Runner{Connect: migratepg.Connect, URL: databaseURL(base, building), Environment: "test", Sources: sources}
	if err = runner.Migrate(ctx); err != nil {
		return false, err
	}
	var full bool
	if err = conn.QueryRow(ctx, copiesFully, building).Scan(&full); err != nil || !full {
		return false, err
	}
	if _, err = conn.Exec(ctx, "ALTER DATABASE "+ident+" ALLOW_CONNECTIONS false"); err != nil {
		return false, err
	}
	if err = waitForTemplate(ctx, conn, building); err != nil {
		return false, err
	}
	// The server refuses to rename a database that is still in use.
	_, err = conn.Exec(ctx, "ALTER DATABASE "+ident+" RENAME TO "+pgx.Identifier{name}.Sanitize())
	return err == nil, err
}

func dropTemplate(name string) string {
	return "DROP DATABASE IF EXISTS " + pgx.Identifier{name}.Sanitize() + " WITH (FORCE)"
}

// removeUnused drops the older templates of other migrations that no process uses or builds.
// It locks them on a connection of its own, which lets go of every lock when it closes.
func removeUnused(ctx context.Context, server *pgx.ConnConfig, prefix, keep string) (err error) {
	conn, err := pgx.ConnectConfig(ctx, server)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeAdmin(ctx, conn)) }()
	rows, err := conn.Query(ctx, "SELECT datname FROM pg_database WHERE starts_with(datname, $1) AND NOT starts_with(datname, $2) AND datdba = current_user::regrole ORDER BY oid DESC OFFSET $3", prefix, keep, spareTemplates)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := removeTemplate(ctx, conn, name); err != nil {
			return fmt.Errorf("remove the unused template %s: %w", name, err)
		}
	}
	return nil
}

func removeTemplate(ctx context.Context, conn *pgx.Conn, database string) error {
	name := strings.TrimSuffix(database, unfinished)
	for _, use := range []string{"build ", "use "} { // In the order that prepare takes them.
		var free bool
		//grail:ignore query-in-loop There are two locks, and the second needs the first.
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", use+name).Scan(&free); err != nil || !free {
			return err
		}
	}
	_, err := conn.Exec(ctx, dropTemplate(database))
	return err
}

func closeTemplates() {
	applicationTemplates.Range(func(key, entry any) bool {
		if lock := entry.(*applicationTemplate).lock; lock != nil {
			_ = closeAdmin(context.Background(), lock)
		}
		applicationTemplates.Delete(key)
		return true
	})
}
