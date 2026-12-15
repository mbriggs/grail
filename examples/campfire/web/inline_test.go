package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"html/template"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/cache"
	"grail/examples/campfire/chat"
	"grail/internal/richbody"
	"grail/internal/testdb"
	"grail/signed"
)

type inlineResult struct {
	Labels     []string
	Recipients []int64
	visible    map[string]string
}

// D13 trial. Compare raw lookup to Rails, then apply Campfire's policy
// separately. A page shares one query, including across repeated tokens.
func inlineLookup(t *testing.T, db *countedQueries, v *signed.Verifier[string], roomID int64, bodies ...string) inlineResult {
	t.Helper()
	type ref struct {
		kind string
		id   int64
	}
	var slots []string
	keys := map[string]ref{}
	ids := map[string][]int64{}
	collect := func(token string) (string, bool) {
		slots = append(slots, token)
		if _, ok := keys[token]; ok {
			return "", false
		}
		gid, err := v.Verify(token)
		path, local := strings.CutPrefix(gid, "gid://campfire/")
		kind, raw, _ := strings.Cut(path, "/")
		id, parseErr := strconv.ParseInt(raw, 10, 64)
		if err == nil && local && (kind == "User" || kind == "CustomEmoji") && parseErr == nil && id > 0 && strconv.FormatInt(id, 10) == raw {
			keys[token] = ref{kind, id}
			ids[kind] = append(ids[kind], id)
		}
		return "", false
	}
	for _, body := range bodies {
		if _, err := richbody.Parse(body, collect); err != nil {
			t.Fatal(err)
		}
	}
	result := inlineResult{Labels: make([]string, len(slots)), visible: map[string]string{}}
	if len(ids) == 0 {
		return result
	}
	rows, err := db.Query(t.Context(), `SELECT 'User',id,'@'||name,
 EXISTS (SELECT FROM memberships WHERE room_id=$3 AND user_id=users.id)
 FROM users WHERE id=ANY($1)
 UNION ALL SELECT 'CustomEmoji',id,':'||name||':',false FROM custom_emojis WHERE id=ANY($2)`, ids["User"], ids["CustomEmoji"], roomID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	labels := map[ref]string{}
	notify := map[ref]bool{}
	notified := map[ref]bool{}
	for rows.Next() {
		var key ref
		var label string
		var member bool
		if err := rows.Scan(&key.kind, &key.id, &label, &member); err != nil {
			t.Fatal(err)
		}
		labels[key] = label
		notify[key] = member
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for i, token := range slots {
		key := keys[token]
		if key.kind == "CustomEmoji" || notify[key] {
			result.visible[token] = labels[key]
		}
		result.Labels[i] = labels[key]
		if notify[key] && !notified[key] {
			result.Recipients = append(result.Recipients, key.id)
			notified[key] = true
		}
	}
	return result
}

func TestInlineReferences(t *testing.T) { compareInline(t, "", false) }
func TestRailsInlineReferences(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action Text comparison")
	}
	compareInline(t, root, false)
}

func TestBrowserInlineEditor(t *testing.T) {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT for the inline editor trial")
	}
	compareInline(t, "", true)
}

func compareInline(t *testing.T, root string, browser bool) {
	t.Helper()
	pool := testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := pool.Exec(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES ('Ada <&>','ada@example.org','unused'),('Bea','bea@example.org','unused'),('Cam','cam@example.org','unused');
 INSERT INTO rooms(creator_id,name,kind) VALUES (1,'Test','open'),(3,'Other','closed');
 INSERT INTO memberships(room_id,user_id) VALUES(1,1),(1,3),(2,2),(2,3);
 INSERT INTO custom_emojis(name,image,content_type) VALUES('wave','x','image/png')`)
	if err != nil {
		t.Fatal(err)
	}
	db := &countedQueries{DB: pool}
	key := []byte("0123456789abcdef0123456789abcdef")
	v, err := signed.New[string]("attachable", key)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(verifier *signed.Verifier[string], path string) string {
		token, err := verifier.SignURL("gid://campfire/"+path, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	tag := func(token string) string {
		return `<action-text-attachment caption="spoof" sgid="` + token + `"></action-text-attachment>`
	}
	other, err := signed.New[string]("other", key)
	if err != nil {
		t.Fatal(err)
	}
	ada := sign(v, "User/1")
	invalid := tag(ada+"x") + tag(sign(other, "User/1"))
	for _, body := range []string{"plain", invalid, tag(sign(v, "Room/1")), tag(sign(v, "User/01")), "<template>" + tag(ada) + "</template>", "<svg>" + tag(ada) + "</svg>"} {
		got := inlineLookup(t, db, v, 1, body)
		if db.calls.Load() != 0 || len(got.Recipients) != 0 || strings.Join(got.Labels, "") != "" {
			t.Fatalf("unexpected lookup %+v", got)
		}
	}
	body := tag(ada) + tag(sign(v, "User/404")) + tag(sign(v, "CustomEmoji/1")) + tag(ada) + tag(sign(v, "User/2")) + invalid
	got := inlineLookup(t, db, v, 1, body)
	if db.calls.Load() != 1 || !slices.Equal(got.Labels, []string{"@Ada <&>", "", ":wave:", "@Ada <&>", "@Bea", "", ""}) || !slices.Equal(got.Recipients, []int64{1}) {
		t.Fatalf("results %+v queries %d", got, db.calls.Load())
	}
	otherRoom := inlineLookup(t, db, v, 2, body)
	if !slices.Equal(otherRoom.Recipients, []int64{2}) || otherRoom.visible[ada] != "" || otherRoom.visible[sign(v, "User/2")] != "@Bea" {
		t.Fatal("room-specific visibility or recipients", otherRoom)
	}
	if root == "" {
		exerciseInline(t, db, v, ada, sign(v, "CustomEmoji/1"), sign(v, "User/2"), invalid, browser)
		return
	}
	var args []string
	for _, pkg := range []string{"activesupport", "activemodel", "activerecord", "actiontext"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	cmd := exec.CommandContext(t.Context(), "ruby", append(args, "../testdata/inline.rb")...)
	source := "<blockquote>" + tag(ada) + " " + tag(sign(v, "CustomEmoji/1")) + " " + tag(ada) + "</blockquote>"
	editor := got.render(t, source, "editor")
	request, err := json.Marshal([]string{body, string(editor.HTML)})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(request)
	cmd.Env = append(os.Environ(), "INLINE_DATABASE="+pool.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var rails struct {
		inlineResult
		Stored, Text string
	}
	if err := json.Unmarshal(out, &rails); err != nil || !slices.Equal(got.Labels, rails.Labels) || !slices.Equal(got.Recipients, rails.Recipients) ||
		rails.Stored != string(got.render(t, source, "store").HTML) || rails.Text != editor.Text {
		t.Fatalf("Go %+v Rails %s (%v)", got, out, err)
	}
}

// The editor shows fresh names. Only the signed identity survives storage.
// Rendered text is current. The searchable column records a snapshot.
func (r inlineResult) render(t *testing.T, source, mode string) richbody.Content {
	t.Helper()
	doc, err := richbody.Parse(source, func(token string) (string, bool) {
		label := r.visible[token]
		if label == "" {
			return "[unavailable]", false
		}
		switch mode {
		case "store":
			return "", true
		case "editor":
			return label, true
		case "display":
			return label, false
		default:
			panic(mode)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func exerciseInline(t *testing.T, db *countedQueries, v *signed.Verifier[string], ada, wave, bea, invalid string, browser bool) {
	t.Helper()
	ctx := t.Context()
	tag := func(token string) string {
		return `<action-text-attachment sgid="` + token + `"></action-text-attachment>`
	}
	source := `<p>Hello <action-text-attachment sgid="` + ada + `" url="spoof" caption="spoof" content="spoof"><b>spoof</b>` + tag(bea) + `</action-text-attachment> ` + tag(wave) + " " + tag(ada) + " " + tag(bea) + invalid + "</p>"
	lookup := func(body string) inlineResult {
		t.Helper()
		db.calls.Store(0)
		result := inlineLookup(t, db, v, 1, body)
		if got := db.calls.Load(); got != 1 {
			t.Fatalf("queries: %d", got)
		}
		return result
	}
	r := lookup(source)
	canonical := string(r.render(t, source, "store").HTML)
	want := `<p>Hello ` + tag(ada) + " " + tag(wave) + " " + tag(ada) + " " + strings.Repeat("[unavailable]", 3) + "</p>"
	if canonical != want {
		t.Fatalf("stored markup %s", canonical)
	}
	display := r.render(t, canonical, "display")
	if display.Text != "Hello @Ada <&> :wave: @Ada <&> "+strings.Repeat("[unavailable]", 3) || string(display.HTML) != "<p>Hello @Ada &lt;&amp;&gt; :wave: @Ada &lt;&amp;&gt; "+strings.Repeat("[unavailable]", 3)+"</p>" {
		t.Fatal(display)
	}
	m := chat.Messages
	saved, err := m.Create(ctx, db, m.CreatorID.Set(3), m.RoomID.Set(1), m.Body.Set(display.Text), m.BodyHtml.Set(canonical))
	if err != nil {
		t.Fatal(err)
	}
	viewer := chat.User{ID: 3}
	load := func() chat.Message {
		t.Helper()
		row, err := viewer.MessageIn(ctx, db, 1, saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	row := load()
	if row.Body != display.Text || row.BodyHtml != canonical {
		t.Fatal(row.Body, row.BodyHtml)
	}
	r = lookup(row.BodyHtml)
	editorDoc := r.render(t, row.BodyHtml, "editor")
	editor := string(editorDoc.HTML)
	if strings.Count(editor, "@Ada &lt;&amp;&gt;") != 2 || string(r.render(t, editor, "store").HTML) != canonical {
		t.Fatal(editor)
	}
	edited := strings.Replace(editor, "Hello", "Edited", 1)
	if browser {
		form, err := frameView.Render(messageViews.Snapshot(), &messageDocument{Frame: true}, editorData{fileCard: messageFile(row), Body: row.Body, Rich: editorDoc.HTML})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "node", "../testdata/inline.mjs")
		cmd.Stdin = strings.NewReader(string(form))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		edited = string(out)
	}
	r = lookup(edited)
	editedHTML := string(r.render(t, edited, "store").HTML)
	editedText := r.render(t, edited, "display").Text
	if _, err = m.Update(ctx, db, row.ID, m.Body.Set(editedText), m.BodyHtml.Set(editedHTML)); err != nil {
		t.Fatal(err)
	}
	row = load()
	if row.BodyHtml != strings.Replace(canonical, "Hello", "Edited", 1) || row.Body != strings.Replace(display.Text, "Hello", "Edited", 1) {
		t.Fatal(row.BodyHtml, row.Body)
	}
	db.calls.Store(0)
	page := make([]string, chat.PageSize)
	for i := range page {
		page[i] = row.BodyHtml
	}
	if got := inlineLookup(t, db, v, 1, page...); db.calls.Load() != 1 || len(got.Labels) != 3*chat.PageSize || !slices.Equal(got.Recipients, []int64{1}) {
		t.Fatalf("page: %+v", got)
	}
	// Resolve before consulting the shared article cache. Membership
	// changes leave the stored message and its timestamp untouched.
	cacheStore := cache.NewMemory[template.HTML](1 << 20)
	snapshot := messageViews.Snapshot()
	card := messageCard{fileCard: messageFile(row), CreatorID: row.CreatorID, CreatorName: row.Creator.Name, CreatedAt: row.CreatedAt}
	article := func(labels inlineResult) string {
		t.Helper()
		card.Body = labels.render(t, row.BodyHtml, "display").HTML
		out, err := card.render(snapshot, cacheStore)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	before := article(r)
	if strings.Count(before, "@Ada") != 2 || !strings.Contains(before, ":wave:") {
		t.Fatal(before)
	}
	if _, err := chat.CustomEmojis.Destroy(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(1)).DeleteAll(ctx, db); err != nil {
		t.Fatal(err)
	}
	row = load()
	r = lookup(row.BodyHtml)
	if len(r.Recipients) != 0 {
		t.Fatal(r.Recipients)
	}
	if after := article(r); strings.Contains(after, "@Ada") || strings.Contains(after, ":wave:") || strings.Count(after, "[unavailable]") != 6 {
		t.Fatal(after)
	}
	for _, mode := range []string{"editor", "display"} {
		got := r.render(t, row.BodyHtml, mode)
		if got.Text != "Edited [unavailable] [unavailable] [unavailable] "+strings.Repeat("[unavailable]", 3) || string(got.HTML) != "<p>"+got.Text+"</p>" {
			t.Fatal(mode, got)
		}
	}
	// The stored labels still match even though the editor and display
	// both hide them. Compare a neutral index on the same message.
	search := func(term string, want int) {
		t.Helper()
		rows, err := viewer.SearchMessages(ctx, db, term)
		if err != nil || len(rows) != want || (want == 1 && rows[0].ID != saved.ID) {
			t.Fatalf("search %q: %d matches, want %d, err %v", term, len(rows), want, err)
		}
	}
	search("Ada", 1)
	search("wave", 1)
	index, err := richbody.Parse(row.BodyHtml, func(string) (string, bool) { return "\uFFFC", false })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, db, row.ID, m.Body.Set(index.Text)); err != nil {
		t.Fatal(err)
	}
	search("Ada", 0)
	search("wave", 0)
	search("Edited", 1)
	if load().BodyHtml != row.BodyHtml {
		t.Fatal("index rewrite changed the signed slots")
	}
	if _, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(3)).DeleteAll(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := viewer.MessageIn(ctx, db, 1, saved.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revoked viewer: %v", err)
	}
	search("Edited", 0)
}
