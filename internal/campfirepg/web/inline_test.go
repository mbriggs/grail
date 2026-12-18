package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

type inlineResult struct {
	Labels   []string
	Mentions []int64
	visible  map[string]string
	docs     []richtext.Document
}

func inlineLookup(t *testing.T, db *countedQueries, v *signed.Verifier[string], roomID int64, bodies ...string) inlineResult {
	t.Helper()
	docs, err := richtext.ScanMany(bodies, v.Verify)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, doc := range docs {
		ids = append(ids, doc.References()...)
	}
	resolved, err := chat.ResolveInline(t.Context(), db, map[int64][]string{roomID: ids})
	if err != nil {
		t.Fatal(err)
	}
	result := inlineResult{docs: docs, visible: resolved[roomID].Labels, Mentions: resolved[roomID].Mentions}
	for _, doc := range docs {
		for _, id := range doc.References() {
			result.Labels = append(result.Labels, result.visible[id])
		}
	}
	return result
}

func TestInlineReferences(t *testing.T) { compareInline(t, "", false) }
func TestRailsInlineReferences(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	compareInline(t, root, false)
}

func TestBrowserInlineEditor(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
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
	if db.calls.Load() != 1 || !slices.Equal(got.Labels, []string{"@Ada <&>", "", ":wave:", "@Ada <&>", "", "", ""}) || !slices.Equal(got.Mentions, []int64{1}) {
		t.Fatalf("results %+v queries %d", got, db.calls.Load())
	}
	db.calls.Store(0)
	mixed, err := inlineBodies(t.Context(), db, v, []chat.Message{
		{ID: 1, RoomID: 1, BodyHtml: body}, {ID: 2, RoomID: 2, BodyHtml: body},
	}, &emojiImages{})
	if err != nil || db.calls.Load() != 1 || strings.Contains(mixed[1].Text, "@Bea") || !strings.Contains(mixed[1].Text, "@Ada") || strings.Contains(mixed[2].Text, "@Ada") || !strings.Contains(mixed[2].Text, "@Bea") {
		t.Fatal("mixed-room visibility", err, mixed)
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
		Stored, Text, Trix, Canonical string
	}
	if err := json.Unmarshal(out, &rails); err != nil || !slices.Equal(got.Labels, rails.Labels) || !slices.Equal(got.Mentions, rails.Mentions) ||
		rails.Stored != quote.stored(t) || rails.Text != editor.Text || rails.Canonical != rails.Stored {
		t.Fatalf("Go %+v Rails %s (%v)", got, out, err)
	}
	imported := inlineLookup(t, db, v, 1, rails.Trix)
	if !strings.Contains(rails.Trix, "data-trix-attachment") || imported.stored(t) != rails.Canonical || imported.editor(t) != editor {
		t.Fatal("Trix and canonical editors disagree", rails.Trix)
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

func (r inlineResult) editor(t *testing.T) richtext.Content {
	t.Helper()
	c, err := r.docs[0].Editor(r.visible, unavailable)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r inlineResult) display(t *testing.T) richtext.Content {
	t.Helper()
	c, err := r.docs[0].Display(r.visible, unavailable)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Exercise the actual socket decision with the same retained event after
// changes in presence, involvement, account state and membership.
func exerciseAlerts(t *testing.T, db *countedQueries, msg chat.Message, v *signed.Verifier[string]) func(bool, bool) {
	ctx := t.Context()
	ada := chat.User{ID: 1}
	s := chat.Sessions
	session, err := s.Create(ctx, db, s.UserID.Set(1), s.TokenDigest.Set("session"), s.UserAgent.Set("test"), s.IPAddress.Set("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := session.RoomMembership(msg.RoomID).First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	event := chat.RoomNotice{MembershipID: m.ID, RoomID: msg.RoomID, MessageID: msg.ID, At: float64(msg.CreatedAt.UnixMicro()) / 1e6}
	check := func(wantVisible, wantAlert bool) {
		t.Helper()
		db.calls.Store(0)
		visible, alert, err := event.Delivery(ctx, db, session, true, v)
		if err != nil || db.calls.Load() != 1 || visible != wantVisible || alert != wantAlert {
			t.Fatalf("visible=%t alert=%t statements=%d err=%v", visible, alert, db.calls.Load(), err)
		}
	}
	plain, err := (chat.User{ID: msg.CreatorID}).Post(ctx, db, msg.RoomID, chat.Post{Body: "@Ada", Imported: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"nothing", "invisible", "everything", "mentions"} {
		if err := ada.SetInvolvement(ctx, db, msg.RoomID, setting); err != nil {
			t.Fatal(err)
		}
		event.MessageID = plain.ID
		check(true, setting == "everything")
		event.MessageID = msg.ID
		check(true, setting == "everything" || setting == "mentions")
	}
	status := func(value string) {
		if _, err := chat.Users.Update(ctx, db, ada.ID, chat.Users.Status.Set(value)); err != nil {
			t.Fatal(err)
		}
	}
	status("banned")
	check(false, false)
	status("active")
	check(true, true)
	visit, err := session.Visit(ctx, db, msg.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if err := visit.Present(ctx, db); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := visit.Leave(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Present marked the message read. Leaving must not rearm an old alert.
	check(false, false)
	next, err := (chat.User{ID: msg.CreatorID}).Post(ctx, db, msg.RoomID, chat.Post{Body: msg.BodyHtml, Rich: true, Attachables: v})
	if err != nil {
		t.Fatal(err)
	}
	check(true, false)
	event.MessageID = next.ID
	event.At = float64(next.CreatedAt.UnixMicro()) / 1e6
	check(true, true)
	if err := (chat.User{ID: msg.CreatorID}).DeleteMessage(ctx, db, msg.RoomID, plain.ID); err != nil {
		t.Fatal(err)
	}
	if err := (chat.User{ID: msg.CreatorID}).DeleteMessage(ctx, db, msg.RoomID, next.ID); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	return check
}

func exerciseInline(t *testing.T, db *countedQueries, v *signed.Verifier[string], ada, wave, bea, invalid string, browser bool) {
	t.Helper()
	ctx := t.Context()
	tag := func(token string) string {
		return `<action-text-attachment sgid="` + token + `"></action-text-attachment>`
	}
	figure := `<figure data-trix-attachment='{"sgid":"` + wave + `","url":"spoof","filename":"spoof","content":"spoof"}' data-trix-attributes='{"caption":"spoof"}'><figcaption>spoof</figcaption></figure>`
	source := `<div>Hello<action-text-attachment sgid="` + ada + `" url="spoof" caption="spoof" content="spoof"><b>spoof</b>` + tag(bea) + `</action-text-attachment>today ` + figure + " " + tag(ada) + " " + tag(bea) + invalid + "</div>"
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
	want := `<div>Hello` + tag(ada) + "today " + tag(wave) + " " + tag(ada) + " " + strings.Repeat("[unavailable]", 3) + "</div>"
	if canonical != want {
		t.Fatalf("stored markup %s", canonical)
	}
	display := lookup(canonical).display(t)
	if display.Text != "Hello@Ada <&>today :wave: @Ada <&> "+strings.Repeat("[unavailable]", 3) || string(display.HTML) != "<div>Hello@Ada &lt;&amp;&gt;today :wave: @Ada &lt;&amp;&gt; "+strings.Repeat("[unavailable]", 3)+"</div>" {
		t.Fatal(display)
	}
	viewer := chat.User{ID: 3}
	post := func(body string) chat.Post { return chat.Post{Body: body, Rich: true, Attachables: v} }
	// Import a file figure without any native attachment tag. A submitted
	// preview and caption never supply the image or its search text.
	file, err := viewer.Post(ctx, db, 1, post(figure))
	if err != nil || file.BodyHtml != tag(wave) || file.Body != "#" {
		t.Fatal(file.BodyHtml, file.Body, err)
	}
	checkFile := func(want string) {
		t.Helper()
		file.Creator = &viewer
		file.Boosts = []chat.Boost{}
		p := conversation{Messages: []chat.Message{file}}
		if err := p.prepareBodies(ctx, db, v); err != nil {
			t.Fatal(err)
		}
		card, err := p.articleCard(file, false, false)
		if err != nil {
			t.Fatal(err)
		}
		// A cache read or write would fail with a nil fragment store.
		html, err := card.render(messageViews.Snapshot(), nil)
		if err != nil || !strings.Contains(string(html), want) || strings.Contains(string(html), wave) || strings.Contains(string(html), "spoof") {
			t.Fatal(html, err)
		}
	}
	checkFile(`alt=":wave:"`)
	only, err := viewer.Post(ctx, db, 1, post(tag(ada)))
	if err != nil || only.SearchDocument == nil || !only.SearchDocument.Valid || len(only.SearchDocument.Lexemes) != 0 {
		t.Fatal("expected a storable mention with no search terms", err)
	}
	saved, err := viewer.Post(ctx, db, 1, post(source))
	if err != nil {
		t.Fatal(err)
	}
	load := func() chat.Message {
		t.Helper()
		row, err := viewer.MessageIn(ctx, db, 1, saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	row := load()
	if row.Body != "Hello#today # # "+strings.Repeat("[unavailable]", 3) || row.BodyHtml != canonical {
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
	if err := viewer.ReviseMessage(ctx, db, 1, row.ID, post(edited)); err != nil {
		t.Fatal(err)
	}
	row = load()
	if row.BodyHtml != editedHTML || row.Body != index {
		t.Fatal("editor and stored document disagree")
	}
	db.calls.Store(0)
	page := make([]string, chat.PageSize)
	for i := range page {
		page[i] = row.BodyHtml
	}
	if got := inlineLookup(t, db, v, 1, page...); db.calls.Load() != 1 || len(got.Labels) != 3*chat.PageSize || !slices.Equal(got.Mentions, []int64{1}) {
		t.Fatalf("page: %+v", got)
	}
	checkAlert := exerciseAlerts(t, db, row, v)
	// A replay of the same event must resolve current membership again.
	renderer := messageRenderer{db: db, links: v}
	payload, err := json.Marshal(map[string]any{"action": "replace", "id": row.ID})
	if err != nil {
		t.Fatal(err)
	}
	event := cable.Message{Position: 1, Payload: payload}
	replacement := func(message chat.Message) string {
		t.Helper()
		db.calls.Store(0)
		out, err := renderer.render(message.RoomID, event)
		if got := db.calls.Load(); got != 4 {
			t.Fatalf("replay queries %d, want three loads and one lookup: %v", got, err)
		}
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
	checkFile(chat.Unavailable)
	if after := replacement(row); strings.Contains(after, "@Ada") || strings.Contains(after, ":wave:") || strings.Count(after, "[unavailable]") != 6 {
		t.Fatal(after)
	}
	row = load()
	checkAlert(false, false)
	r = lookup(row.BodyHtml)
	if len(r.Mentions) != 0 {
		t.Fatal(r.Mentions)
	}
	for _, got := range []richtext.Content{r.editor(t), r.display(t)} {
		if got.Text != "Edited[unavailable]today [unavailable] [unavailable] "+strings.Repeat("[unavailable]", 3) || string(got.HTML) != "<div>"+got.Text+"</div>" {
			t.Fatal(got)
		}
	}
	// The stored index contains no display labels, even before the next edit.
	search := func(term string, want int) {
		t.Helper()
		rows, err := viewer.SearchMessages(ctx, db, term)
		if err != nil || len(rows) != want || (want == 1 && rows[0].ID != saved.ID) {
			t.Fatalf("search %q: %d matches, want %d, err %v", term, len(rows), want, err)
		}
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
