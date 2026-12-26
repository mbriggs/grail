package turbo_test

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/turbo"
	"github.com/mbriggs/grail/web"
)

type review struct {
	Text string
	ID   int64
}

func (r review) Path() string { return "/reviews/" + strconv.FormatInt(r.ID, 10) }

type livePage struct {
	Stream  turbo.Audience
	Reviews []review
}

type liveController struct {
	web.Controller
	shop  *shop
	state *atomic.Value
}

const (
	progressPage web.View[*liveController, livePage] = "progress/index"
	reviewRow    web.View[helper.Base, review]       = "reviews/_row"
	reviewPage   web.View[*liveController, livePage] = "reviews/index"
)

// The stream's rule guards the socket only. Pages and buttons need the same one.
func (c *liveController) Filters() web.Filters[*liveController] {
	return web.Filters[*liveController]{{Name: "member", Before: func(c *liveController, ctx context.Context) (web.Response, error) {
		member, err := c.shop.exists(ctx, "SELECT count(*) FROM viewers WHERE token=$1 AND product=7", viewer(c.Request))
		if err != nil || member {
			return nil, err
		}
		return web.Head(403), nil
	}}}
}

// Create always rejects, like a form with a mistake in it.
func (c *liveController) Create(ctx context.Context) (web.Response, error) { return c.page(ctx, 422) }

func (c *liveController) Index(ctx context.Context) (web.Response, error) { return c.page(ctx, 200) }

func (c *liveController) page(ctx context.Context, status int) (web.Response, error) {
	rows, err := c.shop.db.Query(ctx, "SELECT id, body FROM reviews ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var found []review
	for rows.Next() {
		var r review
		if err := rows.Scan(&r.ID, &r.Text); err != nil {
			return nil, err
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return web.Render(c, reviewPage, livePage{c.shop.reviews.For(7), found}, status), nil
}

func (c *liveController) Destroy(ctx context.Context) (web.Response, error) {
	id := c.Request.PathValue("id")
	err := c.shop.write(ctx, func(tx record.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM reviews WHERE id=$1", id); err != nil {
			return err
		}
		return c.shop.reviews.For(7).Remove(ctx, tx, "review_"+id)
	})
	return web.Head(204), err
}

// Progress answers like a job's page: each reader's own form, and a redirect at the end.
func (c *liveController) Progress(context.Context) (web.Response, error) {
	switch state := c.state.Load().(string); state {
	case "done":
		return c.Redirect("/done", 302), nil
	case "down":
		return func(w http.ResponseWriter) error {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(503)
			_, err := io.WriteString(w, "<!doctype html><title>Restarting</title>")
			return err
		}, nil
	default:
		return web.Render(c, progressPage, livePage{Stream: c.shop.reviews.For(7), Reviews: []review{{Text: state}}}, 200), nil
	}
}

const progressSource = `<!doctype html><title>Progress</title>{{ CSRFMetaTags() }}{{ ImportmapTags() }}
{{ TurboStreamFrom(data.Stream, refresh: "progress") }}
{% TurboFrameTag("progress", refresh: "morph") do %}
<details><summary>Help</summary>Wait</details>
{% for row in data.Reviews %}<p role="status">{{ row.Text }}</p>{% end %}
{{ ButtonTo("Retry", "/reviews") }}
{% end %}`

// addReview stands in for another visitor's write.
func (s *shop) addReview(ctx context.Context, views web.PinnedViews, text string) error {
	return s.write(ctx, func(tx record.Tx) error {
		r := review{Text: text}
		if err := record.ScanRow(ctx, tx, "INSERT INTO reviews(body) VALUES($1) RETURNING id", []any{text}, &r.ID); err != nil {
			return err
		}
		return s.reviews.For(7).Append(ctx, tx, views, "list", reviewRow, r)
	})
}

// reloadProgress stands in for a job reporting its progress.
func (s *shop) reloadProgress(ctx context.Context) error {
	return s.write(ctx, func(tx record.Tx) error { return s.reviews.For(7).Reload(ctx, tx, "progress") })
}

const layout = `<!doctype html><title>Reviews</title>{{ CSRFMetaTags() }}{{ ImportmapTags() }}
{{ TurboStreamFrom(data.Stream, refresh: "reviews") }}
{{ ButtonTo("Save", "/reviews") }}
<form action="/reviews" data-turbo="true" data-turbo-frame="reviews"><button>Filter</button><button data-turbo-frame="other">Other</button></form>
<turbo-frame id="other"></turbo-frame>
{% TurboFrameTag("reviews") do %}<ul id="list">{% for row in data.Reviews %}{% render "reviews/row", row %}{% end %}</ul>{% end %}`

const rowSource = `<li id="review_{{ data.ID }}">{{ data.Text }} {{ TurboButtonTo("Delete", data.Path(), method: "delete") }}</li>`

func liveSite(t *testing.T) *httptest.Server {
	t.Helper()
	s := newShop(t)
	s.exec(t, "CREATE TABLE reviews(id integer PRIMARY KEY, body text)")
	source := fstest.MapFS{}
	for _, name := range []string{"application.js", "live.js", "turbo.min.js", "stimulus.min.js", "stimulus-loading.js", "controllers/application.js", "controllers/index.js"} {
		data, err := fs.ReadFile(os.DirFS("../cmd/grail/javascript"), name)
		check(t, err)
		source["assets/"+name] = &fstest.MapFile{Data: data}
	}
	assets, err := web.LoadAssets(source, "assets")
	check(t, err)
	imports, err := web.NewImportmap(assets, web.Pins{
		"application": "application.js", "live": "live.js", "@hotwired/turbo-rails": "turbo.min.js", "@hotwired/stimulus": "stimulus.min.js",
		"@hotwired/stimulus-loading": "stimulus-loading.js", "controllers": "controllers/",
	})
	check(t, err)
	views, err := web.LoadViews(fstest.MapFS{
		"reviews/index.html.grail":  {Data: []byte(layout)},
		"reviews/_row.html.grail":   {Data: []byte(rowSource)},
		"progress/index.html.grail": {Data: []byte(progressSource)},
	}, reviewRow, reviewPage, progressPage)
	check(t, err)
	state := new(atomic.Value)
	state.Store("0 done")
	public := http.NewServeMux()
	public.Handle("GET /assets/{name...}", assets)
	public.Handle("GET /cable", s.streams)
	public.HandleFunc("POST /test/add", func(w http.ResponseWriter, r *http.Request) {
		if failed := s.addReview(r.Context(), views.Snapshot(), r.FormValue("text")); failed != nil {
			http.Error(w, failed.Error(), 500)
		}
	})
	public.HandleFunc("GET /done", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		testcases.WriteString(t, w, "<!doctype html><title>Done</title>")
	})
	public.HandleFunc("POST /test/state", func(w http.ResponseWriter, r *http.Request) {
		state.Store(r.FormValue("state"))
		if failed := s.reloadProgress(r.Context()); failed != nil {
			http.Error(w, failed.Error(), 500)
		}
	})
	public.HandleFunc("POST /test/signout", func(w http.ResponseWriter, r *http.Request) {
		if _, failed := s.db.Exec(r.Context(), "DELETE FROM viewers WHERE token=$1", r.FormValue("viewer")); failed != nil {
			http.Error(w, failed.Error(), 500)
		}
	})
	public.HandleFunc("POST /test/remove", func(w http.ResponseWriter, r *http.Request) {
		if _, failed := s.db.Exec(r.Context(), "UPDATE viewers SET product=8 WHERE token=$1", r.FormValue("viewer")); failed != nil {
			http.Error(w, failed.Error(), 500)
		}
	})
	mux := http.NewServeMux()
	controller := liveController{Controller: web.Controller{Views: views, Importmap: imports}, shop: s, state: state}
	routes := web.NewRoutes(mux)
	routes.Resources("reviews", "id", web.BindActions(controller,
		web.Methods[*liveController]{Index: (*liveController).Index, Create: (*liveController).Create, Destroy: (*liveController).Destroy}))
	routes.Resources("progress", "id", web.BindActions(controller, web.Methods[*liveController]{Index: (*liveController).Progress}))
	handler, err := web.App{Public: public, Scripts: &web.ScriptPolicy{Scripts: []string{"/assets/"}, Importmap: imports}}.Handler(mux)
	check(t, err)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Turbo-Frame") == "progress" && strings.HasPrefix(state.Load().(string), "slow") {
			w = slowBody{w}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

// slowBody sends the headers half a second before the body.
type slowBody struct{ http.ResponseWriter }

func (w slowBody) Write(body []byte) (int, error) {
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		return 0, err
	}
	time.Sleep(500 * time.Millisecond)
	return w.ResponseWriter.Write(body)
}

// grail:cross checks delivery, recovery and access in all three engines.
func TestBrowserLiveUpdates(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Parallel()
	runLive(t, "live")
}

// grail:cross checks frames that each reader loads again, in all three engines.
func TestBrowserReload(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Parallel()
	runLive(t, "reload")
}

func runLive(t *testing.T, script string) {
	t.Helper()
	server := liveSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if out, err := testcases.Node(ctx, "testdata/"+script+".mjs", server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
