package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
	"grail/internal/testdb"
	"grail/signed"
)

type inlineResult struct {
	Labels     []string
	Recipients []int64
}

// D13 trial. Only compare attachment slots and notification eligibility.
// No input caption or label becomes trusted HTML.
func inlineLookup(t *testing.T, db *countedQueries, v *signed.Verifier[string], body string) inlineResult {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	type ref struct {
		kind string
		id   int64
	}
	var slots []ref
	ids := map[string][]int64{}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "action-text-attachment" {
			continue
		}
		var key ref
		for _, a := range n.Attr {
			if a.Key != "sgid" {
				continue
			}
			gid, err := v.Verify(a.Val)
			path, local := strings.CutPrefix(gid, "gid://campfire/")
			kind, raw, _ := strings.Cut(path, "/")
			id, parseErr := strconv.ParseInt(raw, 10, 64)
			if err == nil && local && (kind == "User" || kind == "CustomEmoji") && parseErr == nil && id > 0 && strconv.FormatInt(id, 10) == raw {
				key = ref{kind, id}
				ids[kind] = append(ids[kind], id)
			}
			break
		}
		slots = append(slots, key)
	}
	result := inlineResult{Labels: make([]string, len(slots))}
	if len(ids) == 0 {
		return result
	}
	rows, err := db.Query(t.Context(), `SELECT 'User',id,'@'||name,
 EXISTS (SELECT FROM memberships WHERE room_id=1 AND user_id=users.id)
 FROM users WHERE id=ANY($1)
 UNION ALL SELECT 'CustomEmoji',id,':'||name||':',false FROM custom_emojis WHERE id=ANY($2)`, ids["User"], ids["CustomEmoji"])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	labels := map[ref]string{}
	notify := map[ref]bool{}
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
	for i, key := range slots {
		result.Labels[i] = labels[key]
		if notify[key] {
			result.Recipients = append(result.Recipients, key.id)
			delete(notify, key)
		}
	}
	return result
}

func TestInlineReferences(t *testing.T) { compareInline(t, "") }
func TestRailsInlineReferences(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action Text comparison")
	}
	compareInline(t, root)
}

func compareInline(t *testing.T, root string) {
	t.Helper()
	pool := testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := pool.Exec(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES ('Ada <&>','ada@example.org','unused'),('Bea','bea@example.org','unused');
 INSERT INTO rooms(creator_id,name,kind) VALUES (1,'Test','open');
 INSERT INTO memberships(room_id,user_id) VALUES(1,1);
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
	for _, body := range []string{"plain", invalid} {
		got := inlineLookup(t, db, v, body)
		if db.calls.Load() != 0 || len(got.Recipients) != 0 || strings.Join(got.Labels, "") != "" {
			t.Fatalf("unexpected lookup %+v", got)
		}
	}
	body := tag(ada) + tag(sign(v, "User/404")) + tag(sign(v, "CustomEmoji/1")) + tag(ada) + tag(sign(v, "User/2")) + invalid
	got := inlineLookup(t, db, v, body)
	if db.calls.Load() != 1 || !slices.Equal(got.Labels, []string{"@Ada <&>", "", ":wave:", "@Ada <&>", "@Bea", "", ""}) || !slices.Equal(got.Recipients, []int64{1}) {
		t.Fatalf("results %+v queries %d", got, db.calls.Load())
	}
	if root == "" {
		return
	}
	var args []string
	for _, pkg := range []string{"activesupport", "activemodel", "activerecord", "actiontext"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	cmd := exec.CommandContext(t.Context(), "ruby", append(args, "../testdata/inline.rb")...)
	cmd.Stdin = strings.NewReader(body)
	cmd.Env = append(os.Environ(), "INLINE_DATABASE="+pool.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var rails inlineResult
	if err := json.Unmarshal(out, &rails); err != nil || !slices.Equal(got.Labels, rails.Labels) || !slices.Equal(got.Recipients, rails.Recipients) {
		t.Fatalf("Go %+v Rails %s (%v)", got, out, err)
	}
}
