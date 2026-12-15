package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/internal/richbody"
	"grail/internal/testdb"
	"grail/record"
	"grail/signed"
)

type inlineResult struct {
	Labels   []string
	Mentions []int64
	visible  map[string]string
	docs     []richbody.Document
}

// D13 trial. Compare raw lookup to Rails, then apply Campfire's policy
// separately. A page shares one query, including across repeated tokens.
func inlineLookup(t *testing.T, db *countedQueries, v *signed.Verifier[string], roomID int64, bodies ...string) inlineResult {
	t.Helper()
	type ref struct {
		kind string
		id   int64
	}
	docs, err := richbody.ScanMany(bodies, v.Verify)
	if err != nil {
		t.Fatal(err)
	}
	var slots []string
	for _, doc := range docs {
		slots = append(slots, doc.References()...)
	}
	keys := map[string]ref{}
	ids := map[string][]int64{}
	for _, gid := range slots {
		if _, ok := keys[gid]; ok {
			continue
		}
		path, local := strings.CutPrefix(gid, "gid://campfire/")
		kind, raw, _ := strings.Cut(path, "/")
		id, parseErr := strconv.ParseInt(raw, 10, 64)
		if local && (kind == "User" || kind == "CustomEmoji") && parseErr == nil && id > 0 && strconv.FormatInt(id, 10) == raw {
			keys[gid] = ref{kind, id}
			ids[kind] = append(ids[kind], id)
		}
	}
	result := inlineResult{Labels: make([]string, len(slots)), visible: map[string]string{}, docs: docs}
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
	members := map[ref]bool{}
	mentioned := map[ref]bool{}
	for rows.Next() {
		var key ref
		var label string
		var member bool
		if err := rows.Scan(&key.kind, &key.id, &label, &member); err != nil {
			t.Fatal(err)
		}
		labels[key] = label
		members[key] = member
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for i, gid := range slots {
		key := keys[gid]
		if key.kind == "CustomEmoji" || members[key] {
			result.visible[gid] = labels[key]
		}
		result.Labels[i] = labels[key]
		if members[key] && !mentioned[key] {
			result.Mentions = append(result.Mentions, key.id)
			mentioned[key] = true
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
		if db.calls.Load() != 0 || len(got.Mentions) != 0 || strings.Join(got.Labels, "") != "" {
			t.Fatalf("unexpected lookup %+v", got)
		}
	}
	body := tag(ada) + tag(sign(v, "User/404")) + tag(sign(v, "CustomEmoji/1")) + tag(ada) + tag(sign(v, "User/2")) + invalid
	got := inlineLookup(t, db, v, 1, body)
	if db.calls.Load() != 1 || !slices.Equal(got.Labels, []string{"@Ada <&>", "", ":wave:", "@Ada <&>", "@Bea", "", ""}) || !slices.Equal(got.Mentions, []int64{1}) {
		t.Fatalf("results %+v queries %d", got, db.calls.Load())
	}
	otherRoom := inlineLookup(t, db, v, 2, body)
	if !slices.Equal(otherRoom.Mentions, []int64{2}) || otherRoom.visible["gid://campfire/User/1"] != "" || otherRoom.visible["gid://campfire/User/2"] != "@Bea" {
		t.Fatal("room-specific visibility or mentions", otherRoom)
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
	quote := inlineLookup(t, db, v, 1, source)
	editor := quote.editor(t)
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
	if err := json.Unmarshal(out, &rails); err != nil || !slices.Equal(got.Labels, rails.Labels) || !slices.Equal(got.Mentions, rails.Mentions) ||
		rails.Stored != quote.stored(t) || rails.Text != editor.Text {
		t.Fatalf("Go %+v Rails %s (%v)", got, out, err)
	}
}

const unavailable = "[unavailable]"

// The search column splits ASCII punctuation even in the C locale.
// A message containing only a slot must also pass the nonblank check.
const slotPlaceholder = "#"

func (r inlineResult) stored(t *testing.T) string {
	t.Helper()
	s, _, err := r.docs[0].Stored(r.visible, unavailable, slotPlaceholder)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (r inlineResult) editor(t *testing.T) richbody.Content {
	t.Helper()
	c, err := r.docs[0].Editor(r.visible, unavailable)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r inlineResult) display(t *testing.T) richbody.Content {
	t.Helper()
	c, err := r.docs[0].Display(r.visible, unavailable)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Room::MessagePusher checks delivery eligibility separately from
// Message::Mentionee. Resolve a single message against current membership.
func checkPushCandidates(t *testing.T, db *countedQueries, msg chat.Message, mentions []int64, want ...int64) {
	t.Helper()
	m, u := chat.Memberships, chat.Users
	active := u.Where(u.Status.Eq("active"))
	interested := m.Involvement.Eq("everything").Or(m.Involvement.Eq("mentions").And(m.UserID.In(mentions...)))
	q := chat.DisconnectedPeers(msg.RoomID, msg.CreatorID).Where(m.UserID.InQuery(u.ID.SelectFrom(active)), interested).Order(m.UserID.Asc())
	db.calls.Store(0)
	got, err := record.Pluck(t.Context(), db, m.UserID.SelectFrom(q))
	if err != nil || db.calls.Load() != 1 || !slices.Equal(got, want) {
		t.Fatalf("push candidates %v, want %v, queries %d: %v", got, want, db.calls.Load(), err)
	}
}

func exercisePushCandidates(t *testing.T, db *countedQueries, msg chat.Message, mentions []int64) {
	t.Helper()
	ctx := t.Context()
	ada := chat.User{ID: 1}
	for _, tc := range []struct {
		setting       string
		plain, tagged []int64
	}{
		{"nothing", nil, nil},
		{"invisible", nil, nil},
		{"everything", []int64{1}, []int64{1}},
		{"mentions", nil, []int64{1}},
	} {
		if err := ada.SetInvolvement(ctx, db, msg.RoomID, tc.setting); err != nil {
			t.Fatal(err)
		}
		checkPushCandidates(t, db, msg, nil, tc.plain...)
		checkPushCandidates(t, db, msg, mentions, tc.tagged...)
	}
	status := func(value string) {
		t.Helper()
		if _, err := chat.Users.Update(ctx, db, ada.ID, chat.Users.Status.Set(value)); err != nil {
			t.Fatal(err)
		}
	}
	status("banned")
	checkPushCandidates(t, db, msg, mentions)
	status("active")
	checkPushCandidates(t, db, msg, mentions, 1)
	s := chat.Sessions
	session, err := s.Create(ctx, db, s.UserID.Set(1), s.TokenDigest.Set("session"), s.UserAgent.Set("test"), s.IPAddress.Set("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	visit, err := session.Visit(ctx, db, msg.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if err := visit.Present(ctx, db); err != nil {
		t.Fatal(err)
	}
	checkPushCandidates(t, db, msg, mentions)
	if err := visit.Leave(ctx, db); err != nil {
		t.Fatal(err)
	}
	checkPushCandidates(t, db, msg, mentions, 1)
}

func exerciseInline(t *testing.T, db *countedQueries, v *signed.Verifier[string], ada, wave, bea, invalid string, browser bool) {
	t.Helper()
	ctx := t.Context()
	tag := func(token string) string {
		return `<action-text-attachment sgid="` + token + `"></action-text-attachment>`
	}
	source := `<p>Hello<action-text-attachment sgid="` + ada + `" url="spoof" caption="spoof" content="spoof"><b>spoof</b>` + tag(bea) + `</action-text-attachment>today ` + tag(wave) + " " + tag(ada) + " " + tag(bea) + invalid + "</p>"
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
	canonical := r.stored(t)
	want := `<p>Hello` + tag(ada) + "today " + tag(wave) + " " + tag(ada) + " " + strings.Repeat("[unavailable]", 3) + "</p>"
	if canonical != want {
		t.Fatalf("stored markup %s", canonical)
	}
	display := lookup(canonical).display(t)
	if display.Text != "Hello@Ada <&>today :wave: @Ada <&> "+strings.Repeat("[unavailable]", 3) || string(display.HTML) != "<p>Hello@Ada &lt;&amp;&gt;today :wave: @Ada &lt;&amp;&gt; "+strings.Repeat("[unavailable]", 3)+"</p>" {
		t.Fatal(display)
	}
	m := chat.Messages
	lone := lookup(tag(ada))
	html, text, err := lone.docs[0].Stored(lone.visible, unavailable, slotPlaceholder)
	if err != nil || html != tag(ada) {
		t.Fatal("lost standalone mention", err)
	}
	only, err := m.Create(ctx, db, m.CreatorID.Set(3), m.RoomID.Set(1), m.Body.Set(text), m.BodyHtml.Set(html))
	if err != nil || only.SearchDocument == nil || !only.SearchDocument.Valid || len(only.SearchDocument.Lexemes) != 0 {
		t.Fatal("expected a storable mention with no search terms", err)
	}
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
	editorDoc := r.editor(t)
	editor := string(editorDoc.HTML)
	if strings.Count(editor, "@Ada &lt;&amp;&gt;") != 2 || lookup(editor).stored(t) != canonical {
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
	editedHTML, index, err := r.docs[0].Stored(r.visible, unavailable, slotPlaceholder)
	if err != nil || index != "Edited#today # # "+strings.Repeat("[unavailable]", 3) {
		t.Fatal(index, err)
	}
	editedText := r.display(t).Text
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
	if got := inlineLookup(t, db, v, 1, page...); db.calls.Load() != 1 || len(got.Labels) != 3*chat.PageSize || !slices.Equal(got.Mentions, []int64{1}) {
		t.Fatalf("page: %+v", got)
	}
	// Include the author and a member of another room. Neither qualifies.
	mentions := append(slices.Clone(r.Mentions), row.CreatorID, 2)
	exercisePushCandidates(t, db, row, mentions)
	// Replay the same message snapshot with fresh visibility. Only the
	// resolved copy may reach the shared article and body caches.
	replacement := func(message chat.Message) string {
		t.Helper()
		body := lookup(message.BodyHtml).display(t)
		message.Body, message.BodyHtml = body.Text, string(body.HTML)
		out, err := renderChange(ctx, db, "replace", message.ID, message)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, `action="replace"`) || strings.Contains(out, ada) || strings.Contains(out, wave) || strings.Contains(out, "spoof") {
			t.Fatal("invalid replacement or leaked signed slot")
		}
		return out
	}
	before := replacement(row)
	if strings.Count(before, "@Ada") != 2 || !strings.Contains(before, `alt=":wave:"`) {
		t.Fatal(before)
	}
	if _, err := chat.CustomEmojis.Destroy(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(1)).DeleteAll(ctx, db); err != nil {
		t.Fatal(err)
	}
	if after := replacement(row); strings.Contains(after, "@Ada") || strings.Contains(after, ":wave:") || strings.Count(after, "[unavailable]") != 6 {
		t.Fatal(after)
	}
	row = load()
	checkPushCandidates(t, db, row, mentions)
	r = lookup(row.BodyHtml)
	if len(r.Mentions) != 0 {
		t.Fatal(r.Mentions)
	}
	for _, got := range []richbody.Content{r.editor(t), r.display(t)} {
		if got.Text != "Edited[unavailable]today [unavailable] [unavailable] "+strings.Repeat("[unavailable]", 3) || string(got.HTML) != "<p>"+got.Text+"</p>" {
			t.Fatal(got)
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
	if _, err := m.Update(ctx, db, row.ID, m.Body.Set(index)); err != nil {
		t.Fatal(err)
	}
	search("Ada", 0)
	search("wave", 0)
	search("Edited today", 1)
	search("Editedtoday", 0)
	if load().BodyHtml != row.BodyHtml {
		t.Fatal("index rewrite changed the signed slots")
	}
	if _, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(3)).DeleteAll(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := viewer.MessageIn(ctx, db, 1, saved.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revoked viewer: %v", err)
	}
	search("Edited today", 0)
}
