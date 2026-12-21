package actioncable_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Both readers start rendering the same retained event. A replacement
// membership must not authorize a frame for the old subscription, even
// when no separate revocation event reaches the socket.
// grail:cross runs this comparison in all three browser engines.
func TestBrowserStreamRevocation(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	bundle := railsBundle(t)
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, `CREATE TABLE readers(id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text UNIQUE);
		INSERT INTO readers(name) VALUES ('kept'), ('removed');
		CREATE TABLE captions(post text PRIMARY KEY, caption text);
		INSERT INTO captions VALUES ('photo', 'sunrise')`)
	if err != nil {
		t.Fatal(err)
	}
	log := cable.Log{DB: pg.Wrap(db)}
	position, err := log.Broadcast(ctx, "posts", []byte("photo"))
	if err != nil {
		t.Fatal(err)
	}
	listener := &cable.Listener{Source: log}
	server := &actioncable.Server{Connect: func(r *http.Request) (actioncable.Connection, error) {
		reader, cookieErr := r.Cookie("reader")
		if cookieErr != nil {
			return actioncable.Connection{}, actioncable.ErrUnauthorized
		}
		subscribe := func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
			var id int
			if scanErr := db.QueryRow(ctx, "SELECT id FROM readers WHERE name=$1", reader.Value).Scan(&id); scanErr != nil {
				return actioncable.Channel{}, scanErr
			}
			sub, resumeErr := listener.Resume("posts", position-1)
			if resumeErr != nil {
				return actioncable.Channel{}, resumeErr
			}
			return actioncable.StreamFrom(sub, func(ctx context.Context, event cable.Message) (any, error) {
				var caption string
				if captionErr := db.QueryRow(ctx, "SELECT caption FROM captions WHERE post=$1", string(event.Payload)).Scan(&caption); captionErr != nil {
					return nil, captionErr
				}
				var allowed bool
				if permissionErr := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM readers WHERE id=$1)", id).Scan(&allowed); permissionErr != nil {
					return nil, permissionErr
				}
				if !allowed {
					return caption, actioncable.ErrReject
				}
				return caption, nil
			})
		}
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"Posts": subscribe}}, nil
	}}
	mux := http.NewServeMux()
	mux.Handle("/cable", server)
	mux.HandleFunc("/client.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, bundle) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<!doctype html>")) })
	site := httptest.NewServer(mux)
	defer site.Close()
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if shutdownErr := server.Shutdown(cleanup); shutdownErr != nil {
			t.Error(shutdownErr)
		}
	}()

	lock, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, lock)
	if _, err := lock.Exec(ctx, "LOCK TABLE captions IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Node(ctx, "testdata/revocation.mjs", site.URL)
	output := make(chan error, 1)
	go func() {
		result, err := cmd.CombinedOutput()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, result)
		}
		output <- err
	}()
	for {
		var waiting int
		if err := lock.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE relation='captions'::regclass
			AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
			AND NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		select {
		case err := <-output:
			t.Fatalf("browser exited before both lookups blocked: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := lock.Exec(ctx, "DELETE FROM readers WHERE name='removed'; INSERT INTO readers(name) VALUES ('removed')"); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-output; err != nil {
		t.Fatal(err)
	}
}
