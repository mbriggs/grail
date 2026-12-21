package web_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/webpush"
)

// grail:cross runs this comparison in all three browser engines.
func TestBrowserSetupRetry(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	runRoomBrowser(t, testapp.Database(t), "setup-retry")
}

func TestBrowserStartup(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	runRoomBrowser(t, testapp.Database(t), "startup")
}

func TestBrowserCampfire(t *testing.T) {
	t.Setenv("SUPPORT_EMAIL", "david@37signals.com")
	t.Setenv("APP_VERSION", "0")
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testapp.Database(t)
	runRoomBrowser(t, db, "room", browserInbox(t, db, "grace@example.org", "/join/"))
}

// Each request delivers the next queued account email and returns its link.
func browserInbox(t *testing.T, db *sql.DB, recipient, prefix string) string {
	t.Helper()
	const origin = "https://campfire.example"
	key := strings.Repeat("de", 32)
	t.Setenv("RESET_KEY", key)
	links, err := accounts.NewMailLinks(key)
	if err != nil {
		t.Fatal(err)
	}
	inbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var path string
		worker := accounts.AccountMailer{Origin: origin, From: "team@example.org", Deliver: func(ctx context.Context, m mailer.Message) error {
			w.Header().Set("X-Job-Request-ID", job.CurrentEnvironment(ctx).RequestID)
			if len(m.To) != 1 || m.To[0].Address != recipient {
				return fmt.Errorf("wrong account mail recipient")
			}
			_, tail, _ := strings.Cut(m.Body, origin)
			path, _, _ = strings.Cut(tail, "\n")
			return nil
		}}
		poll, err := worker.Poll(sqlite.Wrap(db), links)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if ok, err := poll(r.Context()); !ok || err != nil || !strings.HasPrefix(path, prefix) {
			t.Errorf("missing mail for %s: %v", prefix, err)
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(path))
	}))
	t.Cleanup(inbox.Close)
	return inbox.URL
}

func TestBrowserModeration(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := roomMembers(t, "Grace")
	// Only the test process can advance worker queues.
	cleanup, registerErr := chat.BannedContent(sqlite.Wrap(db), web.LoadMessageStreams().Remove)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	jobs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/moderation" {
			if ok, err := cleanup(r.Context()); !ok || err != nil {
				http.Error(w, "missing cleanup", 500)
			}
			return
		}
		if r.Method == "POST" && r.URL.Path == "/directory" {
			if _, err := db.ExecContext(r.Context(), `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<1001)
 INSERT INTO users(name,email_address,password_digest)
 SELECT printf('Visitor %04d',n),n||'@example.org','unused' FROM seq`); err != nil {
				http.Error(w, err.Error(), 500)
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer jobs.Close()
	runRoomBrowser(t, db, "moderation", token, second, jobs.URL)
}

var readers = testdb.SQLiteFixture(func(t testing.TB, db *sql.DB) [2]string {
	token, second := addMembers(t, db, "<em>Kevin</em>")
	if _, err := (chat.RoomChange{Type: chat.Open, Name: "HQ"}).Save(t.Context(), events.Store{DB: sqlite.Wrap(db)}, 1, 0); err != nil {
		t.Fatal(err)
	}
	return [2]string{token, second}
}, database.Migrations)

func twoReaders(t testing.TB) (*sql.DB, string, string) {
	t.Helper()
	db, tokens := readers(t)
	return db, tokens[0], tokens[1]
}

func roomMembers(t testing.TB, name string) (*sql.DB, string, string) {
	t.Helper()
	db := testapp.Database(t)
	token, second := addMembers(t, db, name)
	return db, token, second
}

func addMembers(t testing.TB, db *sql.DB, name string) (string, string) {
	records := sqlite.Wrap(db)
	t.Helper()
	ctx := t.Context()
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (accounts.MailLinks{}).Join(ctx, records, invite.Code, "", accounts.Registration{Name: name, Email: "pat@example.org", Password: "other secret"})
	if err != nil {
		t.Fatal(err)
	}
	return token, second
}

func TestBrowserRoomSelfRemoval(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, owner, member := twoReaders(t)
	runRoomBrowser(t, db, "room-self-removal", owner, member)
}

func TestBrowserMissedMessages(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "missed", token, second)
}

// Exercise the upstream consumer against Campfire's real socket. Change
// membership without a disconnect broadcast so each access check stands alone.
func TestBrowserRoomResubscription(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	client := filepath.Join(root, "actioncable/app/assets/javascripts/actioncable.esm.js")
	db, _, reader := twoReaders(t)
	records := sqlite.Wrap(db)
	render := web.LoadMessageStreams().Append
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	control := http.NewServeMux()
	control.Handle("/", app.Handler)
	control.HandleFunc("GET /probe", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<!doctype html>")) })
	control.HandleFunc("GET /client.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, client) })
	control.HandleFunc("POST /replace", func(w http.ResponseWriter, r *http.Request) {
		if _, err := db.ExecContext(r.Context(), `DELETE FROM memberships WHERE room_id=1 AND user_id=2;
 INSERT INTO memberships(room_id,user_id) VALUES(1,2)`); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	control.HandleFunc("POST /remove", func(w http.ResponseWriter, r *http.Request) {
		if _, err := db.ExecContext(r.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=2"); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	control.HandleFunc("POST /publish", func(w http.ResponseWriter, r *http.Request) {
		for _, room := range []int64{1, 2} {
			msg := chat.Draft{Body: fmt.Sprintf("news for room %d", room)}
			if _, err := msg.Publish(r.Context(), events.Store{DB: records}, room, 1, render); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
	})
	app.Handler = control
	runBrowser(t, app, "room-resubscription", reader)
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserDelivery(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	users := accounts.Users
	if _, err := users.Where(users.ID.Eq(1)).UpdateAll(t.Context(), sqlite.Wrap(db), users.Name.Set("J$Z$ $constructor$")); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "delivery", token, second)
}

func addPromptEmojis(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	icon, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"basecamp", "campfire"} {
		if err := chat.AddEmoji(ctx, sqlite.Wrap(db), 1, name, icon); err != nil {
			t.Fatal(err)
		}
	}
}

func seedRoomPosts(t *testing.T, db *sql.DB, count int) {
	t.Helper()
	streams := web.LoadMessageStreams()
	for i := range count {
		draft := chat.Draft{Body: fmt.Sprintf("Post %d", i)}
		if _, err := draft.Publish(t.Context(), events.Store{DB: sqlite.Wrap(db)}, 1, 1, streams.Append); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBrowserBoostPrompt(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	addPromptEmojis(t, db)
	seedRoomPosts(t, db, 24)
	runRoomBrowser(t, db, "boost-prompt", token)
}

func TestBrowserComposer(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Run("concurrent edits", func(t *testing.T) {
		db, token, second := twoReaders(t)
		runRoomBrowser(t, db, "concurrent-edits", token, second)
	})
	t.Run("edit near screen edge", func(t *testing.T) {
		db, token, _ := twoReaders(t)
		seedRoomPosts(t, db, 24)
		runRoomBrowser(t, db, "edit-position", token)
	})
	t.Run("drafts and replies", func(t *testing.T) {
		db, token, second := twoReaders(t)
		addPromptEmojis(t, db)
		runRoomBrowser(t, db, "composer", token, second)
	})
	t.Run("boosts and emoji", func(t *testing.T) {
		db, token, second := twoReaders(t)
		addPromptEmojis(t, db)
		// Keep the boost editor low enough to be obscured by a phone keyboard.
		seedRoomPosts(t, db, 6)
		runRoomBrowser(t, db, "boosts", token, second)
	})
	t.Run("mentions and rich text", richMessages)
}

func richMessages(t *testing.T) {
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	// Start with stored Trix markup, bypassing the current editor and write path.
	archive, err := (chat.RoomChange{Type: chat.Open, Name: "Archive"}).Save(ctx, events.Store{DB: records}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := (chat.UserSearch{RoomID: archive.ID, Query: "Kevin"}).Suggestions(ctx, records, 1)
	if err != nil || len(matches.Users) != 1 {
		t.Fatal("archive mention", err)
	}
	body := `<div>Hello <strong>bold</strong> <em>italic</em> <del>gone</del> <a href="https://example.com/">link</a><br>second line</div>` +
		"<h1>Heading</h1><blockquote>quoted</blockquote><pre>line 1\nline 2</pre><ul><li>one</li><li>two</li></ul><ol><li>first</li></ol>" +
		`<div>Hey <action-text-attachment sgid="` + matches.Users[0].Token + `" content-type="application/octet-stream"></action-text-attachment></div>`
	if _, err := db.ExecContext(ctx, "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES (?,1,?,'trix',?)", archive.ID, body, time.Now().UnixMicro()); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "rich-messages", token)
}

func TestBrowserMessageIdentity(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "message-identity", token, second)
}

func TestBrowserPresence(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	for _, users := range [][]int64{{2}, {1}} {
		if _, err := (chat.RoomChange{Type: chat.Direct, Users: users}).Save(t.Context(), events.Store{DB: sqlite.Wrap(db)}, 1, 0); err != nil {
			t.Fatal(err)
		}
	}
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n int
		if err := db.QueryRowContext(r.Context(), "SELECT count(*) FROM visits WHERE user_id=1 AND room_id=1 AND present_until>=?", time.Now().UnixMicro()).Scan(&n); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		testcases.WriteString(t, w, fmt.Sprint(n))
	}))
	defer probe.Close()
	runRoomBrowser(t, db, "presence", token, second, probe.URL)
}

func runRoomBrowser(t *testing.T, db *sql.DB, script string, args ...string) {
	t.Helper()
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	runBrowser(t, app, script, args...)
}

func shutdownSockets(t *testing.T, app *web.Application) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	defer cancel()
	if err := app.Sockets.Shutdown(ctx); err != nil {
		t.Error(err)
	}
}

func runBrowser(t *testing.T, app *web.Application, script string, args ...string) {
	t.Helper()
	server := httptest.NewServer(app)
	defer server.Close()
	// Allow startup and teardown around Playwright's own 30s navigation
	// deadline so a stalled page reports the action and its call log.
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	defer shutdownSockets(t, app)
	cmd := testcases.Node(ctx, append([]string{"testdata/" + script + ".mjs", server.URL}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v (context: %v)\n%s", script, err, ctx.Err(), out)
	}
}

func TestBrowserPushRegistration(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'https://web.push.apple.com/abc','abc','xyz','test',1,1)`); err != nil {
		t.Fatal(err)
	}
	// Resolve the same endpoint publicly for the first user and after
	// password rotation, then refuse it when DNS changes for the next session.
	var resolutions atomic.Int32
	app, err := web.RoutesWithPushLookup(records, func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "web.push.apple.com" {
			t.Errorf("unexpected push host %q", host)
		}
		ip := "8.8.8.8"
		if resolutions.Add(1) > 2 {
			ip = "169.254.169.254"
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	runBrowser(t, app, "push", token, second)
	if got := resolutions.Load(); got != 3 {
		t.Fatalf("got %d endpoint validations, want 3", got)
	}
	if any, err := accounts.PushSubscriptions.Exists(t.Context(), records); err != nil || any {
		t.Fatal("device subscription survived sign out", err)
	}
}

func TestBrowserPushBell(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	public := configurePush(t)
	runRoomBrowser(t, db, "bell", token, public)
}

func configurePush(t *testing.T) string {
	t.Helper()
	public, _, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAPID_PUBLIC_KEY", public)
	return public
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserMessageCode(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "code", token, second)
}

func TestBrowserMessageSounds(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	runRoomBrowser(t, db, "sounds", token, second)
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserMessageFiles(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Run("file picker", func(t *testing.T) {
		db, token, _ := twoReaders(t)
		runRoomBrowser(t, db, "file-picker", token)
	})
	t.Run("upload and manage", func(t *testing.T) {
		db, token, _ := twoReaders(t)
		runRoomBrowser(t, db, "files", token)
	})
	t.Run("touch sharing", func(t *testing.T) {
		db, token, _ := twoReaders(t)
		runRoomBrowser(t, db, "touch-sharing", token)
	})
	t.Run("existing inline file", inlineFile)
	t.Run("failed uploads", uploadFailures)
	t.Run("changes during editing", func(t *testing.T) {
		db, token, second := twoReaders(t)
		runRoomBrowser(t, db, "file-changes", token, second)
	})
}

func inlineFile(t *testing.T) {
	db, session, _ := twoReaders(t)
	ctx := t.Context()
	// Reproduce Once's prepared variant fixture, including a signed rich
	// text reference that the current composer cannot create.
	icon, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'','file',1);
 INSERT INTO message_files(message_id,filename,byte_size,media_type,preview) VALUES(1,'moon.jpg',12800,'image/jpeg',?)`, icon); execErr != nil {
		t.Fatal(execErr)
	}
	key, err := accounts.SigningSecret(ctx, sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	files, err := signed.New[string]("campfire/message-file", key)
	if err != nil {
		t.Fatal(err)
	}
	token, err := files.Sign(messageFileID(t, db, 1), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	body := `<blockquote><action-text-attachment sgid="file.` + token + `"></action-text-attachment></blockquote>`
	if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,?,'quote',2)", body); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "inline-file", session)
}

func uploadFailures(t *testing.T) {
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	room, err := (chat.RoomChange{Type: chat.Closed, Name: "Private", Users: []int64{1, 2}}).Save(ctx, events.Store{DB: records}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	// WebKit cannot synthesize a redirect through Playwright route.fulfill.
	// Send a real login redirect from the same origin on every engine.
	var expired atomic.Bool
	next := app.Handler
	app.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/expired-upload" {
			expired.Store(true)
			http.Redirect(w, r, "/session/new", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
	runBrowser(t, app, "upload-failures", token, fmt.Sprint(room.ID))
	if !expired.Load() {
		t.Fatal("upload never reached the login redirect")
	}
	for user, want := range map[int64]bool{1: false, 2: true} {
		if member, err := chat.Member(ctx, records, user, room.ID); err != nil || member != want {
			t.Fatalf("user %d after revocation: membership %v, want %v, %v", user, member, want, err)
		}
	}
	if posted, err := chat.Messages.Where(chat.Messages.RoomID.Eq(room.ID)).Exists(ctx, records); err != nil || posted {
		t.Fatalf("upload after revocation: posted %v, %v", posted, err)
	}
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserMessageMedia(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	poll, registerErr := chat.PrepareMedia(sqlite.Wrap(db), web.LoadMessageStreams().Replace)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, err := poll(r.Context()); err != nil || !ok {
			t.Errorf("prepare media: %v %v", ok, err)
			w.WriteHeader(500)
		}
	}))
	defer worker.Close()
	runRoomBrowser(t, db, "media", token, worker.URL)
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserVoiceNotes(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	runRoomBrowser(t, db, "voice", token)
}

func TestBrowserLoginTabs(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, _, _ := twoReaders(t)
	runRoomBrowser(t, db, "login-tabs")
}

func TestBrowserResetRetry(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, _, _ := twoReaders(t)
	runRoomBrowser(t, db, "reset-retry", browserInbox(t, db, "ada@example.org", "/session/password_resets/"))
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserLogin(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("SUPPORT_EMAIL", "david@37signals.com")
	t.Setenv("APP_VERSION", "0")
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	name := "37signals"
	if err := accounts.UpdateSettings(t.Context(), records, 1, accounts.Settings{Name: &name}); err != nil {
		t.Fatal(err)
	}
	inbox := browserInbox(t, db, "ada@example.org", "/session/password_resets/")
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	// WebKit omits custom headers on the redirect. Capture each reset
	// response independently of the worker that delivers its email.
	var resetID atomic.Pointer[string]
	handler := app.Handler
	app.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.Method == http.MethodPost && r.URL.Path == "/session/password_resets" {
			id := w.Header().Get("X-Request-ID")
			if resetID.Swap(&id) != nil {
				t.Error("previous reset request was not checked")
			}
		}
	})
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		id := resetID.Swap(nil)
		if id == nil || *id == "" {
			http.Error(w, "missing reset request ID", http.StatusInternalServerError)
			return
		}
		w.Header().Set("X-Request-ID", *id)
	}))
	defer probe.Close()
	runBrowser(t, app, "login", inbox, probe.URL)
	if count, err := accounts.Sessions.Where(accounts.Sessions.UserID.Eq(1)).Count(t.Context(), records); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestBrowserAppearance(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, second := twoReaders(t)
	runRoomBrowser(t, db, "appearance", admin, second)
}

func TestBrowserHistoryMerge(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	runRoomBrowser(t, testapp.Database(t), "history-merge")
}

func TestBrowserCatchUp(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, second := twoReaders(t)
	if _, err := db.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<120)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT 1,2,'Earlier '||n,'old-'||n,n FROM seq`); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "catch-up", token, second)
}

func TestBrowserRoomCreationPolicy(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, member := twoReaders(t)
	runRoomBrowser(t, db, "room-creation-policy", admin, member)
}

func TestBrowserEmojiPolicy(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, member := twoReaders(t)
	runRoomBrowser(t, db, "emoji-policy", admin, member)
}

func TestBrowserLogoRetry(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	runRoomBrowser(t, db, "logo-retry", admin)
}

func TestBrowserAccountSettings(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("RESET_KEY", strings.Repeat("da", 32))
	db, admin, _ := twoReaders(t)
	runRoomBrowser(t, db, "account-settings", admin)
	settings, err := (accounts.Viewer{UserID: 1, Administrator: true}).AccountSettings(t.Context(), sqlite.Wrap(db))
	if err != nil || !settings.RestrictRoomCreation || settings.VoiceNotesEnabled || settings.VerifyEmailAddresses || settings.Name != "Our chat" {
		t.Fatal(settings, err)
	}
}

func TestBrowserInlineEditor(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	icon, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.AddEmoji(t.Context(), records, 1, "wave", icon); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "inline", token)

	// Keep verified references, never the picker labels or editor markup.
	for id, want := range []int{1, 3} {
		message, err := chat.Messages.Find(t.Context(), records, int64(id+1))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(message.Body, `<action-text-attachment sgid="`) != want ||
			strings.Contains(message.Body, "Kevin") || strings.Contains(message.Body, "contenteditable") {
			t.Fatalf("message %d did not preserve %d signed slots", message.ID, want)
		}
	}
}

func TestBrowserRepairMessages(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, reader := twoReaders(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,1,?1,'repair',1),(1,1,?1,'remove',2)`, strings.Repeat("<div>", 110)+"private import"); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "repair-messages", admin, reader)
}
