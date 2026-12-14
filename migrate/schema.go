package migrate

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Dump writes schema-only SQL and the exact applied set under the migration lock.
func (r Runner) Dump(ctx context.Context, path string) error {
	if r.SQLitePath != "" {
		_, err := r.sqliteDump(ctx, path, false)
		return err
	}
	conn, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(conn)
	return r.dump(ctx, conn, path)
}

// RefreshSnapshot leaves an existing snapshot untouched when the database
// has no migration history table yet. Check and dump under the same lock.
func (r Runner) RefreshSnapshot(ctx context.Context, path string) (bool, error) {
	if r.SQLitePath != "" {
		return r.sqliteDump(ctx, path, true)
	}
	conn, err := r.acquire(ctx)
	if err != nil {
		return false, err
	}
	defer releaseLock(conn)
	var initialized bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&initialized); err != nil || !initialized {
		return false, err
	}
	return true, r.dump(ctx, conn, path)
}

func (r Runner) dump(ctx context.Context, conn *pgx.Conn, path string) error {
	versions, err := applied(ctx, conn)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(path), ".grail-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	if err := r.tool(ctx, out, "pg_dump", "--schema-only", "--no-owner", "--no-privileges"); err != nil {
		return err
	}
	var ids []Version
	for v := range versions {
		ids = append(ids, v)
	}
	slices.Sort(ids)
	for _, v := range ids {
		if _, err := fmt.Fprintf(out, "\nINSERT INTO public.schema_migrations(version) VALUES ('%d');\n", v); err != nil {
			return err
		}
	}
	if err := out.Chmod(0644); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil {
		fresh, err := os.ReadFile(out.Name())
		if err != nil {
			return err
		}
		if bytes.Equal(comparableDump(old), comparableDump(fresh)) {
			return nil
		}
	}
	return os.Rename(out.Name(), path)
}

// Load restores a trusted pg_dump script into a fresh database in one transaction.
func (r Runner) Load(ctx context.Context, path string) error {
	if r.SQLitePath != "" {
		return r.sqliteLoad(ctx, path)
	}
	conn, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(conn)
	// pg_dump covers all application schemas. Template databases may already
	// contain relations installed by extensions.
	var occupied bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (
		SELECT FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
		AND c.relkind IN ('r','p','f','v','m','S')
		AND NOT EXISTS (
			SELECT FROM pg_catalog.pg_depend d
			WHERE d.classid = 'pg_catalog.pg_class'::regclass
			AND d.objid = c.oid AND d.deptype = 'e'
		)
	)`).Scan(&occupied); err != nil {
		return err
	}
	if occupied {
		return fmt.Errorf("schema already initialized")
	}
	if path == "-" {
		path = "./-" // psql treats a bare dash as stdin.
	}
	if err := r.tool(ctx, nil, "psql", "-X", "-q", "--set=ON_ERROR_STOP=1", "--single-transaction", "--file", path); err != nil {
		return err
	}
	return r.initialize(ctx, conn)
}

// libpq treats + literally. Preserve the original options and their order
// instead of round-tripping them through form encoding.
func toolURL(raw string) (string, string, bool, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return "", "", false, fmt.Errorf("schema tools require a PostgreSQL URL")
	}
	pw, set := u.User.Password()
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	var options []string
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key, err = url.PathUnescape(strings.Trim(key, " "))
		if err != nil {
			return "", "", false, fmt.Errorf("invalid PostgreSQL URL option")
		}
		if key != "password" {
			options = append(options, pair)
			continue
		}
		pw, err = url.PathUnescape(strings.Trim(value, " "))
		if err != nil {
			return "", "", false, fmt.Errorf("invalid PostgreSQL URL password")
		}
		set = true
	}
	u.RawQuery = strings.Join(options, "&")
	return u.String(), pw, set, nil
}

func (r Runner) tool(ctx context.Context, out *os.File, name string, args ...string) error {
	db, pw, set, err := toolURL(r.URL)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, name, append(args, "--no-password", "--dbname", db)...)
	if set {
		cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
	}
	if out != nil {
		cmd.Stdout = out
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// pg_dump generates a fresh random key on each invocation. Ignore only
// a matching pair of guard keys for comparison. Keep both in the file.
var guard = regexp.MustCompile(`(?m)^\\(un)?restrict ([A-Za-z0-9]+)$`)

func comparableDump(data []byte) []byte {
	pair := guard.FindAllSubmatch(data, 3)
	if len(pair) != 2 || len(pair[0][1]) != 0 || len(pair[1][1]) == 0 || !bytes.Equal(pair[0][2], pair[1][2]) {
		return data
	}
	return guard.ReplaceAll(data, []byte(`\\${1}restrict`))
}
