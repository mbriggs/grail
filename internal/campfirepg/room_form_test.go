package main

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"golang.org/x/net/html"
)

// Read controls as the browser sees them, including decoded attribute values.
func checkRoomForm(t *testing.T, body, action, name string, members ...string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	check(t, err)
	var selected []string
	var form, alert, field, token, edit bool
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		attrs := map[string]string{}
		for _, a := range n.Attr {
			attrs[a.Key] = a.Val
		}
		if n.Data == "form" && attrs["action"] == action {
			form = true
		}
		if attrs["role"] == "alert" && n.FirstChild != nil {
			alert = true
		}
		if n.Data != "input" {
			continue
		}
		switch attrs["name"] {
		case "authenticity_token":
			token = attrs["value"] != ""
		case "_method":
			edit = edit || attrs["value"] == "PATCH"
		case "room[name]":
			field = attrs["value"] == name
		case "user_ids[]":
			if attrs["value"] == "999" {
				t.Fatal("unknown member became a candidate")
			}
			if _, ok := attrs["checked"]; ok {
				selected = append(selected, attrs["value"])
			}
		}
	}
	if !form || !alert || !token || !field || edit != strings.HasSuffix(action, "/1") || !slices.Equal(selected, members) {
		t.Errorf("form=%v alert=%v token=%v name=%v edit=%v selected=%v", form, alert, token, field, edit, selected)
	}
}

func TestRoomFormSubmissions(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	expect(t, member.request("/rooms/1", nil, nil), 200, "")
	for _, tc := range []struct {
		path, name   string
		ids, checked []string
	}{
		{"/rooms/closeds", "  ", []string{"2", "2"}, []string{"2"}},
		{"/rooms/closeds/1", `<b title="x">Team & Co</b>`, []string{"2", "999"}, []string{"2"}},
		{"/rooms/closeds/1", "No members", nil, nil},
	} {
		values := url.Values{"room[name]": {tc.name}, "user_ids[]": tc.ids}
		if strings.HasSuffix(tc.path, "/1") {
			values.Set("_method", "PATCH")
		}
		res := admin.request(tc.path, values, nil)
		expect(t, res, 422, "")
		checkRoomForm(t, res.Body.String(), tc.path, tc.name, tc.checked...)
	}
	invalid := url.Values{"_method": {"PATCH"}, "room[name]": {" "}}
	expect(t, member.request("/rooms/closeds/1", invalid, nil), 403, "")
	for _, ids := range [][]string{{"bad"}, {""}, {"", "1", "2"}, {"1", "0"}, {"1", "9223372036854775808"}} {
		invalid["user_ids[]"] = ids
		expect(t, admin.request("/rooms/closeds/1", invalid, nil), 400, "")
	}
	for _, tc := range []struct {
		names  []string
		status int
	}{
		{[]string{"Team", "Other"}, 400},
		{[]string{"Bad\xff"}, 422},
		{[]string{"Bad\x00"}, 422},
	} {
		values := url.Values{"_method": {"PATCH"}, "room[name]": tc.names, "user_ids[]": {"1", "2"}}
		expect(t, admin.request("/rooms/closeds/1", values, nil), tc.status, "")
	}
	for _, key := range []string{"room[name]", "user_ids[]"} {
		values := url.Values{"_method": {"PATCH"}, "room[name]": {"Team"}, "user_ids[]": {"1", "2"}}
		expect(t, admin.requestFile("/rooms/closeds/1", values, key, "field.txt", []byte("3")), 400, "")
	}
	rooms, err := chat.Rooms.All(t.Context(), db)
	check(t, err)
	if len(rooms) != 1 || rooms[0].Name != "All Talk" || rooms[0].Kind != "open" {
		t.Fatal("failed form changed room")
	}
	members, err := chat.Memberships.All(t.Context(), db)
	check(t, err)
	if len(members) != 2 {
		t.Fatal("failed form changed membership")
	}
	values := url.Values{
		"_method": {"PATCH"}, "room[name]": {"Team"}, "user_ids[]": {"1", "2"},
		"room[kind]": {"direct"}, "room[creator_id]": {"2"}, "room[id]": {"77"},
	}
	expect(t, admin.request("/rooms/closeds/1?room[name]=Other", values, nil), 302, "/rooms/1")
	room, err := chat.Rooms.Find(t.Context(), db, 1)
	check(t, err)
	if room.Name != "Team" || room.Kind != "closed" || room.CreatorID != rooms[0].CreatorID {
		t.Fatal("room accepted fields outside the operation", room)
	}
}

func TestBrowserClosedRoomFilter(t *testing.T) {
	db := browserDatabase(t)
	admin, _ := installed(t, db)
	ctx := t.Context()
	_, err := db.Exec(ctx, `
INSERT INTO users(name,email_address,password_digest)
SELECT name, n || '@example.org', 'unused' FROM unnest($1::text[]) WITH ORDINALITY AS u(name,n)`,
		[]string{"Mary Ann Lee", "Mary Brown", "Sean O'Brien", "Dr. Who", "3D Studio", `Dwayne "The Rock" Johnson`})
	check(t, err)
	_, err = db.Exec(ctx, `
INSERT INTO users(name,email_address,password_digest)
SELECT 'Person ' || i, 'person' || i || '@example.org', 'unused' FROM generate_series(1,13) i;
INSERT INTO users(name,email_address,password_digest,status) VALUES ('Inactive','off@example.org','unused','deactivated')`)
	check(t, err)
	const path = "/rooms/closeds/new"
	if strings.Contains(admin.request(path, nil, nil).Body.String(), `type="search"`) {
		t.Fatal("filter shown for only 20 active people")
	}
	_, err = db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Person 14','last@example.org','unused')`)
	check(t, err)
	if !strings.Contains(admin.request(path, nil, nil).Body.String(), `type="search"`) {
		t.Fatal("missing filter for 21 active people")
	}
	browserScenario(t, db, "filter_people", "")
}
