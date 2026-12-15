package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"grail/examples/campfire/web"
)

func TestPeopleDirectory(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, _ := installed(t, db)
	ctx := t.Context()
	_, err := db.Exec(ctx, `
 INSERT INTO users(name,email_address,password_digest,status)
 VALUES ('Давид <b>', 'd@example.org','secret','active'),
 ('Straße','s@example.org','secret','active'),('Давид','b@example.org','secret','banned'),
 ('Давид','off@example.org','secret','deactivated');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2);
 INSERT INTO rooms(creator_id,name,kind) VALUES(2,'Private','closed');
 INSERT INTO memberships(room_id,user_id) VALUES(2,2);
 `)
	check(t, err)
	const path = "/autocompletable/users"
	type option struct {
		Name   string
		Value  int64
		SGID   string
		Avatar string `json:"avatar_url"`
	}
	lookup := func(query string) []option {
		t.Helper()
		r := ada.request(path+".json?"+query, nil, nil)
		expect(t, r, 200, "")
		var list []option
		check(t, json.Unmarshal(r.Body.Bytes(), &list))
		if list == nil || strings.Contains(r.Body.String(), "@example.org") || strings.Contains(r.Body.String(), "secret") {
			t.Fatal(r.Body)
		}
		return list
	}
	expect(t, newBrowser(web.Routes(db)).request(path, nil, nil), 302, "/session/new")
	expect(t, ada.request(path+"?filter=%00", nil, nil), 422, "")
	expect(t, ada.request(path+"?page=0", nil, nil), 422, "")
	query := "query=" + url.QueryEscape("дав")
	list := lookup(query)
	if len(list) != 1 || list[0].Name != "Давид &lt;b&gt;" || list[0].Value != 2 || list[0].SGID == "" {
		t.Fatal(list)
	}
	handler := ada.handler
	for _, tc := range []struct {
		suffix string
		accept []string
		json   bool
	}{
		{"", []string{"text/html;q=0.3", "application/json; charset=utf-8"}, true},
		{"", []string{"application/json;q=0.3", "text/html"}, false},
		{"", []string{"application/json;q=0"}, false},
		{"", []string{"text/html;q=0, */*"}, true},
		{"", []string{"application/*"}, true},
		{".json", []string{"text/html"}, true},
	} {
		ada.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header["Accept"] = tc.accept
			handler.ServeHTTP(w, r)
		})
		response := ada.request(path+tc.suffix+"?"+query, nil, nil)
		expect(t, response, 200, "")
		varies := strings.Contains(strings.Join(response.Header().Values("Vary"), ","), "Accept")
		if json.Valid(response.Body.Bytes()) != tc.json || varies != (tc.suffix == "") {
			t.Errorf("%q: type %q, vary %q", tc.accept, response.Header().Get("Content-Type"), response.Header().Values("Vary"))
		}
	}
	ada.handler = handler
	expect(t, ada.request(list[0].Avatar, nil, nil), 302, "/assets/default-avatar.svg")
	expect(t, ada.request("/users/2/avatar", nil, nil), 404, "")
	_, err = db.Exec(ctx, "INSERT INTO avatars(user_id,data) VALUES(2,'picture')")
	check(t, err)
	avatar := ada.request(list[0].Avatar, nil, nil)
	expect(t, avatar, 200, "")
	if avatar.Body.String() != "picture" {
		t.Fatal("wrong avatar")
	}
	expect(t, ada.request("/users/"+list[0].SGID+"x/avatar", nil, nil), 404, "")
	r := ada.request(path+"?room_id=1&query=other&filter="+url.QueryEscape("ДАВ"), nil, nil)
	expect(t, r, 200, "")
	if !strings.Contains(r.Body.String(), `data-mention="`+list[0].SGID+`"`) || !strings.Contains(r.Body.String(), "Давид &lt;b&gt;") {
		t.Fatal(r.Body)
	}
	if len(lookup("room_id=1&"+query)) != 1 || len(lookup("room_id=1&query=STRASSE")) != 0 || len(lookup("query=STRASSE")) != 1 {
		t.Fatal("room or Unicode filter")
	}
	for _, room := range []string{"0", "bad", "2", "3"} {
		expect(t, ada.request(path+"?room_id="+room, nil, nil), 404, "")
	}
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=1 AND room_id=1")
	check(t, err)
	expect(t, ada.request(path+".json?room_id=1&"+query, nil, nil), 404, "")
	_, err = db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) SELECT 'X',i||'@example.org','secret' FROM generate_series(1,25)i`)
	check(t, err)
	first, second := lookup("filter=x"), lookup("filter=x&page=2")
	if len(first) != 20 || len(second) != 5 || first[19].Value >= second[0].Value {
		t.Fatal(first, second)
	}
}
