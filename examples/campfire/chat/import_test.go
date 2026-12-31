package chat

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/png"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
	"golang.org/x/image/webp"
)

type historyFixture struct {
	pool *sql.DB
	history
}

func exportHistory(t *testing.T, source string) historyFixture {
	t.Helper()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	var b []byte
	if source == "discord" {
		b = testdata.BundledDiscord(t)
	} else {
		b = testdata.Export(t, source)
	}
	plan, err := imports.Inspect(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return historyFixture{pool: db, history: history{db: records, creator: 1, plan: plan, limit: 1024, fetch: func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		if source == "discord" {
			return plan.Download(ctx, path, f, 1024)
		}
		data := []byte("Ship it")
		if f.Name == "avatar" {
			data = testdata.AvatarPNG(t)
		}
		return storage.SpoolUpload(bytes.NewReader(data), f.Name, "", 1024)
	}}}
}

func checkHistory(t *testing.T, db *sql.DB, checks map[string]int) {
	t.Helper()
	for condition, want := range checks {
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+condition).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d want %d (%v)", condition, n, want, err)
		}
	}
}

func TestImportHistory(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"slack", "discord"} {
		t.Run(source, func(t *testing.T) {
			h := exportHistory(t, source)
			for range 2 {
				if err := h.run(t.Context()); err != nil {
					t.Fatal(err)
				}
				h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) {
					t.Fatal("replay fetched a file")
					return nil, nil
				}
			}
			checkHistory(t, h.pool, map[string]int{
				"memberships WHERE unread_at IS NOT NULL": 0, "grail_jobs_pending": 0, "grail_cable_messages": 0,
				"message_file_parts WHERE data=CAST('Ship it' AS BLOB)":                                                         1,
				"message_search_index WHERE message_search_index MATCH 'notes'":                                                 map[string]int{"slack": 3, "discord": 1}[source],
				"message_search_index WHERE body='notes.txt'":                                                                   1,
				"message_search_index WHERE body='Notes from the call'":                                                         map[string]int{"slack": 1}[source],
				"message_search_index WHERE body='Saw your note in #design'":                                                    map[string]int{"slack": 1}[source],
				"avatars JOIN users ON users.id=user_id WHERE users.name='Mira Lund' AND substr(data,9,4)=CAST('WEBP' AS BLOB)": 1,
				"avatars":                      2,
				"users WHERE name='Mira Lund'": 1,
				"messages WHERE body LIKE '%<blockquote><div>Morning%'": map[string]int{"slack": 1, "discord": 2}[source],
			})
			if source == "slack" {
				checkAttribution(t, h.pool, 1, "Jason,Mira Lund,Deploybot,Mira Lund,Mira Lund,Pia Guest,CI",
					"👍🏼 Mira Lund,:partyparrot: Jason,:partyparrot: Mira Lund")
				checkHistory(t, h.pool, map[string]int{
					"users WHERE name='Deploybot' AND role='bot'": 1,
					"messages WHERE body LIKE '%<blockquote><div>Morning team, the plan is here. @Mira Lund can you look? 🎉</div></blockquote>%'": 1,
					"users WHERE name='Mira Lund' AND email_address='mira@example.com'":                                                           1,
					"users WHERE name='Pia Guest' AND email_address IS NULL":                                                                      1,
					"messages": 10, "rooms": 4, "boosts": 3, "users": 6, "rooms WHERE id=1 AND messages_count=7": 1,
					"memberships JOIN rooms ON rooms.id=room_id WHERE rooms.name='leadership'":                                 2,
					"memberships JOIN rooms ON rooms.id=room_id WHERE rooms.type='Rooms::Direct' AND involvement='everything'": 2,
					"users WHERE name IN ('Pia Guest','Otto Berg') AND status='deactivated'":                                   2,
					"messages WHERE creator_id=1 AND created_at=1709280000000100":                                              1,
					"boosts WHERE content='👍🏼' AND created_at=1709280000000100":                                                1,
				})
			} else {
				checkAttribution(t, h.pool, 2, "Mira Lund,Otto,Otto,CI,Otto", "👍 Otto,:partyparrot: Mira Lund")
				checkHistory(t, h.pool, map[string]int{
					"users WHERE name='CI' AND role='bot'": 1,
					"messages WHERE body LIKE '%<blockquote><div>Morning team, @Otto can you look at snake_case_names? spoiler</div></blockquote>%'": 2,
					"users WHERE name IN ('Mira Lund','Otto','CI') AND email_address IS NULL":                                                        3,
					"messages": 5, "rooms": 2, "users": 4, "boosts": 2, "rooms WHERE name='general' AND type='Rooms::Closed' AND messages_count=5": 1,
					"memberships WHERE room_id=2": 4, "import_origins WHERE room_id=2": 2,
					"messages WHERE body LIKE '%Thread reply%' AND body LIKE '%Morning team%'": 1,
					"messages WHERE created_at=1709283720001000 AND body=''":                   1,
				})
			}
		})
	}
}

// Check identities after origin matching and replay, including the file
// posted immediately after its caption and boosts on the original post.
func checkAttribution(t *testing.T, db *sql.DB, room int, authors, boosts string) {
	t.Helper()
	var gotAuthors, gotBoosts string
	err := db.QueryRowContext(t.Context(), `WITH history AS (SELECT * FROM messages WHERE room_id=?)
SELECT (SELECT group_concat(u.name ORDER BY m.created_at,m.id)
        FROM history m JOIN users u ON u.id=m.creator_id),
       (SELECT group_concat(b.content||' '||u.name ORDER BY b.id)
        FROM boosts b JOIN users u ON u.id=b.booster_id
        WHERE b.message_id=(SELECT id FROM history ORDER BY created_at,id LIMIT 1))`, room).Scan(&gotAuthors, &gotBoosts)
	if err != nil || gotAuthors != authors || gotBoosts != boosts {
		t.Errorf("authors %q, boosts %q, error %v; want %q and %q", gotAuthors, gotBoosts, err, authors, boosts)
	}
}

func TestRoomCleanupDuringRejoin(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"import", "between deletes", "rollback"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			h := exportHistory(t, "discord")
			if err := h.run(ctx); err != nil {
				t.Fatal(err)
			}
			if err := DestroyRoom(ctx, events.Store{DB: h.db}, h.creator, 2, Closed); err != nil {
				t.Fatal(err)
			}
			checkHistory(t, h.pool, map[string]int{"memberships WHERE room_id=2": 0, "messages WHERE room_id=2": 5})
			room, members, messages := 1, 1, 6
			switch phase {
			case "import":
				// The importer already resolved its destination when the
				// administrator removed the room. A new author gains access.
				m := imports.Message{Key: "discord/message/late", Author: imports.Person{ID: "112233", Name: "Pat"}, Parts: []string{"Late arrival"}, CreatedAt: time.Now()}
				if err := h.write(ctx, 2, m); err != nil {
					t.Fatal(err)
				}
			case "between deletes":
				// The first deletion commits with a new membership. Every
				// subsequent writer must see it, including the final cascade.
				_, err := h.pool.ExecContext(ctx, `CREATE TRIGGER rejoin AFTER DELETE ON messages
 BEGIN INSERT OR IGNORE INTO memberships(room_id,user_id) VALUES(OLD.room_id,1); END`)
				if err != nil {
					t.Fatal(err)
				}
				messages = 4
			case "rollback":
				if _, err := h.pool.ExecContext(ctx, "BEGIN; INSERT INTO memberships(room_id,user_id) VALUES(2,1); ROLLBACK"); err != nil {
					t.Fatal(err)
				}
				room, members, messages = 0, 0, 0
			}
			poll, registerErr := RoomCleanup(h.db)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			if worked, err := poll(ctx); !worked || err != nil {
				t.Fatal(worked, err)
			}
			checkHistory(t, h.pool, map[string]int{
				"rooms WHERE id=2": room, "memberships WHERE room_id=2": members,
				"messages WHERE room_id=2": messages, "message_search_index": messages,
				"grail_jobs_pending WHERE queue='rooms.destroy'": 0,
			})
		})
	}
}

func TestImportedSignIn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := exportHistory(t, "discord")
	if err := h.run(ctx); err != nil {
		t.Fatal(err)
	}
	user, err := accounts.Users.Where(accounts.Users.Name.Eq("Mira Lund")).First(ctx, h.db)
	if err != nil || user.EmailAddress != nil {
		t.Fatal(user.ID, err)
	}
	person, err := (accounts.Viewer{UserID: h.creator, Administrator: true}).Person(ctx, h.db, user.ID)
	if err != nil || person.Email != "" {
		t.Fatal(person.Email, err)
	}
	if requestResetErr := accounts.RequestReset(ctx, h.db, person.Email); requestResetErr != nil {
		t.Fatal(requestResetErr)
	}
	checkHistory(t, h.pool, map[string]int{"grail_jobs_pending": 0})

	link, err := accounts.TransferToken(ctx, h.db, h.creator, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.AcceptTransfer(ctx, h.db, link, "")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := accounts.Resume(ctx, h.db, token); err != nil || id != user.ID {
		t.Fatal(id, err)
	}
	if _, err := accounts.UpdateProfile(ctx, events.Store{DB: h.db}, user.ID, token, accounts.ProfileEdit{Name: new("Mira"), Email: new("")}); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.UpdateProfile(ctx, events.Store{DB: h.db}, user.ID, token, accounts.ProfileEdit{Email: new("other@example.org")}); !errors.Is(err, accounts.ErrChallenge) {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"users WHERE name='Mira' AND email_address IS NULL": 1})
}

func TestImportReactionNeedsIdentity(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"slack", "discord"} {
		t.Run(source, func(t *testing.T) {
			h := exportHistory(t, source)
			m := imports.Message{
				Key: source + "/message/1", CreatedAt: time.Now(), Parts: []string{"hello"},
				Author:    imports.Person{ID: "42", Name: "Mira"},
				Reactions: []imports.Reaction{{Content: "👍", People: []imports.Person{{}}}},
			}
			if err := h.write(t.Context(), 1, m); !errors.Is(err, imports.ErrUnreadable) {
				t.Errorf("missing reactor ID: %v", err)
			}
			checkHistory(t, h.pool, map[string]int{"boosts": 0, "messages": 0, "import_origins": 0})
			m.Reactions[0].People[0] = m.Author
			if err := h.write(t.Context(), 1, m); err != nil {
				t.Fatal(err)
			}
			checkHistory(t, h.pool, map[string]int{"boosts": 1, "boosts WHERE booster_id=1": 0})
		})
	}
}

func TestImportAtomicity(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := h.pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	m := imports.Message{Key: "slack/message/C01/1", Parts: []string{"hello"}, CreatedAt: time.Now(), Files: []imports.File{{Name: "a.txt"}}, Reactions: []imports.Reaction{{Content: "👍", People: []imports.Person{{ID: "U02", Name: "Mira"}, {ID: "U02", Name: "Mira"}}}}}
	exec(`CREATE TRIGGER stop_import BEFORE INSERT ON import_origins WHEN NEW.message_id IS NOT NULL BEGIN SELECT RAISE(ABORT,'late fault'); END`)
	if err := h.write(ctx, 1, m); err == nil || !strings.Contains(err.Error(), "late fault") {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"users": 1, "messages": 0, "message_files": 0, "message_search_index": 0, "boosts": 0, "import_origins": 0})
	exec("DROP TRIGGER stop_import")
	if err := h.write(ctx, 1, imports.Message{Key: "slack/message/C01/empty", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 0, "import_origins": 0})
	// Force both callers past the fast check before either starts its transaction.
	h.pool.SetMaxOpenConns(2)
	download := h.fetch
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	h.fetch = func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return download(ctx, path, f)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- h.write(ctx, 1, m) }()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	checkHistory(t, h.pool, map[string]int{"users": 2, "messages": 2, "message_files": 1, "message_search_index": 2, "boosts": 1, "import_origins": 2})
	exec("DELETE FROM messages")
	h.fetch = download
	if err := h.write(ctx, 1, m); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 2, "boosts": 1})
}

func TestImportedFileQuote(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	ctx := t.Context()
	file := imports.Message{Key: "slack/message/C01/1", CreatedAt: time.Now(), Files: []imports.File{{Name: "a&b.txt"}}}
	if err := h.write(ctx, 1, file); err != nil {
		t.Fatal(err)
	}
	reply := imports.Message{Key: "slack/message/C01/2", CreatedAt: time.Now(), ReplyTo: file.Key, Parts: []string{"received <mailto:jz@example.com|jz@example.com>"}}
	if err := h.write(ctx, 1, reply); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages WHERE body LIKE '%<blockquote><div>a&amp;b.txt</div></blockquote>%'": 1})
	msg, err := Messages.Find(ctx, h.db, 2)
	if err != nil {
		t.Fatal(err)
	}
	bodies, err := messageBodies(ctx, h.db, 1, []string{msg.Body}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{`<a href="/rooms/1/@1">#</a>`, `<a href="mailto:jz@example.com">jz@example.com</a>`} {
		if !strings.Contains(msg.Body, link) || !strings.Contains(string(bodies[0].content.HTML), link) {
			t.Errorf("missing %s in stored %s or displayed %s", link, msg.Body, bodies[0].content.HTML)
		}
	}
}

func TestImportBoundaries(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "discord")
	ctx := t.Context()
	h.creator = 999
	if err := h.run(ctx); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatal(err)
	}
	h.creator = 1
	h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) { return nil, nil }
	if err := h.run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.write(ctx, 1, imports.Message{Key: "discord/message/900", ReplyTo: "discord/message/301", CreatedAt: time.Now(), Parts: []string{"public reply"}}); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages WHERE room_id=1 AND body LIKE '%Morning%'": 0, "messages WHERE body LIKE '%notes.txt couldn%copied over%'": 1})
}

func TestResumeHistory(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "discord")
	ctx := t.Context()
	interrupted := errors.New("worker stopped")
	h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) { return nil, interrupted }
	if err := h.run(ctx); !errtree.Exact(err, interrupted) {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 1, "boosts": 2, "message_files": 0})
	if err := ImportHistory(ctx, h.db, h.creator, h.plan, 1024); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 5, "boosts": 2, "message_files": 1, "users": 4})
	// A deleted destination must release both the channel and thread keys.
	if _, err := h.pool.ExecContext(ctx, "DELETE FROM rooms WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 0, "import_origins WHERE room_id IS NOT NULL": 0})
	if err := ImportHistory(ctx, h.db, h.creator, h.plan, 1024); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"messages": 5, "boosts": 2, "message_files": 1, "users": 4, "rooms WHERE id>2": 1})
}

func TestImportAvatarSize(t *testing.T) {
	t.Parallel()
	var source bytes.Buffer
	if err := png.Encode(&source, image.NewGray(image.Rect(0, 0, 512, 1024))); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, (1<<20)+1)
	copy(data, source.Bytes())
	h := history{fetch: func(context.Context, string, imports.File) (*storage.Upload, error) {
		return storage.SpoolUpload(bytes.NewReader(data), "avatar.png", "", int64(len(data)))
	}}
	if got, err := h.thumbnail(t.Context(), importPhoto{}); err != nil || got != nil {
		t.Fatal("expected oversized avatar to be skipped", err)
	}
	data = data[:1<<20]
	got, err := h.thumbnail(t.Context(), importPhoto{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(got))
	if err != nil || cfg.Width != 256 || cfg.Height != 512 {
		t.Fatal(cfg, err)
	}
}

func TestImportAvatarOriginChanged(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	h.pool.SetMaxOpenConns(1)
	fetch := h.fetch
	changed := false
	h.fetch = func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		if f.URL == "https://avatars.example.com/pia_72.png" {
			return nil, nil
		}
		if f.URL == "https://avatars.example.com/mira_192.png" {
			// Both accounts are eligible. The picture belongs to neither
			// once its source identity changes during the download.
			result, err := h.pool.ExecContext(ctx, `UPDATE import_origins
 SET user_id=(SELECT id FROM users WHERE name='Pia Guest')
 WHERE user_id=(SELECT id FROM users WHERE name='Mira Lund')`)
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			changed = true
		}
		return fetch(ctx, path, f)
	}
	if err := h.run(t.Context()); err != nil || !changed {
		t.Fatal(err, changed)
	}
	checkHistory(t, h.pool, map[string]int{"avatars": 0})
}

func TestImportAvatar(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h.pool.SetMaxOpenConns(1)
	fetch := h.fetch
	interrupted := errors.New("stopped before avatar")
	h.fetch = func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		if f.Name == "avatar" {
			return nil, interrupted
		}
		return fetch(ctx, path, f)
	}
	if err := h.run(ctx); !errtree.Exact(err, interrupted) {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{"avatars": 0, "messages": 10})
	// A matched account that already has a password never needs a download.
	jason := h.plan.Members["U01"]
	jason.Avatar = "https://avatars.example.com/jason.png"
	h.plan.Members["U01"] = jason
	var requests int
	h.fetch = func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		requests++
		// A write from the download hook also proves the importer released
		// its only database connection before making the network request.
		var query string
		switch f.URL {
		case "https://avatars.example.com/mira_192.png":
			query = "UPDATE users SET password_digest='claimed' WHERE name='Mira Lund'"
		case "https://avatars.example.com/pia_72.png":
			query = "INSERT INTO avatars(user_id,data,version) SELECT id,x'01',123 FROM users WHERE name='Pia Guest'"
		default:
			t.Fatalf("unexpected download %q", f.URL)
		}
		if _, err := h.pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
		return fetch(ctx, path, f)
	}
	for range 2 {
		if err := h.run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if requests != 2 {
		t.Fatalf("got %d downloads", requests)
	}
	checkHistory(t, h.pool, map[string]int{"avatars": 1, "avatars WHERE version=123 AND data=x'01'": 1, "messages": 10})
}

func TestDiscordStickerAuthor(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "discord")
	const raw = `{"channel":{"id":"10","name":"general"},"messages":[
		{"id":"801","timestamp":"2024-01-01T00:00:00Z","author":{"id":"91","name":"Pat"},"content":"","stickers":[{"name":"wave"}]},
		{"id":"802","timestamp":"2024-01-01T00:00:01Z","author":{"id":"92","name":"Sam"},"type":"GuildMemberJoin","content":""}
	]}`
	p, err := imports.Inspect(strings.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ImportHistory(t.Context(), h.db, 1, p, 1024); err != nil {
			t.Fatal(err)
		}
		checkHistory(t, h.pool, map[string]int{
			"memberships JOIN users ON users.id=user_id JOIN rooms ON rooms.id=room_id WHERE users.name='Pat' AND rooms.name='general'": 1,
			"users WHERE name='Sam'": 0,
			"messages":               0,
		})
	}
}

func TestDiscordAccess(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "discord")
	load := func(channel, id string) {
		t.Helper()
		raw := `{"channel":{` + channel + `},"messages":[{"id":"` + id + `","timestamp":"2024-01-01T00:00:00Z","author":{"id":"4","name":"Pat"},"content":"hello","mentions":[{"id":"9","name":"Zed"}]}]}`
		p, err := imports.Inspect(strings.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		if err := ImportHistory(t.Context(), h.db, 1, p, 1024); err != nil {
			t.Fatal(err)
		}
	}
	load(`"id":"10","name":"general"`, "11")
	load(`"id":"11","name":"public","type":"GuildPublicThread","categoryId":"10"`, "12")
	load(`"id":"13","name":"private","type":"GuildPrivateThread","categoryId":"10"`, "14")
	load(`"id":"15","name":"orphan","type":"GuildPublicThread","categoryId":"99"`, "16")
	checkHistory(t, h.pool, map[string]int{
		"rooms WHERE name='general' AND messages_count=2":                                        1,
		"rooms WHERE name IN ('private','orphan') AND type='Rooms::Closed' AND messages_count=1": 2,
		"users WHERE name='Pat'": 1,
		"users WHERE name='Zed'": 1,
		"memberships JOIN users ON users.id=user_id WHERE users.name='Zed' AND room_id=1":  1,
		"memberships JOIN users ON users.id=user_id WHERE users.name='Zed' AND room_id<>1": 0,
		"memberships JOIN users ON users.id=user_id WHERE users.name='Pat' AND room_id<>1": 3,
	})
}

func TestSlackDestination(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	jason := h.plan.Members["U01"]
	jason.Email = strings.ToUpper(jason.Email)
	h.plan.Members["U01"] = jason
	ctx := t.Context()
	if _, err := (Draft{Body: "first"}).Publish(ctx, events.Store{DB: h.db}, 1, 1, func(Post) ([]byte, error) { return []byte("posted"), nil }); err != nil {
		t.Fatal(err)
	}
	h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) { return nil, nil }
	if err := h.run(ctx); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.pool, map[string]int{
		"import_origins WHERE key='slack/user/U01' AND user_id=1":   1,
		"rooms WHERE id=1 AND messages_count=1":                     1,
		"rooms WHERE name='general' AND id<>1 AND messages_count=7": 1,
		"messages WHERE body LIKE '%notes.txt couldn%copied over%'": 1,
		"messages WHERE body LIKE '%xoxe-123%'":                     0,
	})
}

func TestSlackDirectMembers(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "slack")
	for i, room := range h.plan.Rooms {
		if room.ID == "D01" {
			h.plan.Rooms[i].Members = []string{"U01", "U03"}
		}
	}
	h.plan.Rooms = append(h.plan.Rooms,
		imports.Room{ID: "D02", Kind: "dms", Members: []string{"U03", "U01"}},
		imports.Room{ID: "D03", Kind: "dms", Members: []string{"U01"}})
	if err := h.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	room := func(id string) int64 {
		t.Helper()
		origin, err := ImportOrigins.Find(t.Context(), h.db, "slack/room/"+id)
		if err != nil || origin.RoomID == nil {
			t.Fatal(id, err)
		}
		return *origin.RoomID
	}
	pair := room("D01")
	if pair != room("D02") || pair == room("D03") {
		t.Error("direct room identity lost a former participant")
	}
	ctx := t.Context()
	otto, err := accounts.Users.Where(accounts.Users.Name.Eq("Otto Berg")).Sole(ctx, h.db)
	if err != nil || otto.Status != "deactivated" {
		t.Fatal(otto.Status, err)
	}
	member, err := Memberships.Find(ctx, h.db, pair, otto.ID)
	if err != nil || member.Involvement != "everything" {
		t.Fatal(member.Involvement, err)
	}
	if _, err := Memberships.Find(ctx, h.db, room("G01"), otto.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("former member in private channel", err)
	}
	if _, err := RoomFor(ctx, h.db, otto.ID, pair); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deactivated account could read the room", err)
	}
}

// The waits are real ones, on a clock that the test moves.
func TestImportWaitsForServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tries := 0
		outages := 0
		up := 3
		h := history{outages: &outages, fetch: func(context.Context, string, imports.File) (*storage.Upload, error) {
			if tries++; tries < up {
				return nil, imports.ErrUnavailable
			}
			return storage.SpoolUpload(strings.NewReader("Ship it"), "notes.txt", "", 10)
		}}
		file, err := h.download(t.Context(), "", imports.File{}, 10)
		if err != nil || file == nil || tries != 3 {
			t.Fatal(file, err, tries)
		}
		testcases.Close(t, file)
		// It never answers again. Three files wait for it, and the rest don't.
		up = math.MaxInt
		for i, want := range []int{4, 4, 4, 1, 1} {
			tries = 0
			if file, err := h.download(t.Context(), "", imports.File{}, 10); file != nil || err != nil || tries != want {
				t.Errorf("file %d: %v %v, %d tries, want %d", i, file, err, tries, want)
			}
		}
	})
}
