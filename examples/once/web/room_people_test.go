package web_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

func addPerson(t *testing.T, db *sql.DB, name string, i int) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES(?,?,'unused')`, name, fmt.Sprintf("picker%d@example.org", i)); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserRoomPeople(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	names := []string{"Mary Ann Lee", "Mary Brown", "Sean O'Brien", "Dr. Who", "3D Studio", `Dwayne "The Rock" Johnson`, "Давид", "Jason"}
	for i, name := range names {
		addPerson(t, db, name, i)
	}
	for i := range 16 {
		addPerson(t, db, fmt.Sprintf("Person %d", i), len(names)+i)
	}
	runRoomBrowser(t, db, "room-people", token)
}

func TestRoomPeople(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	s := signedIn(t, app, token)
	for i := range 17 {
		addPerson(t, db, "Person", i)
	}
	for _, n := range []int{20, 21} {
		addPerson(t, db, "Person", n)
		body := s.Get("/rooms/closeds/new", 200).Body.String()
		if strings.Contains(body, "<people-filter") != (n > 20) || !strings.Contains(body, `type="hidden" name="user_ids[]" value="1"`) || strings.Count(body, `name="user_ids[]"`) != n {
			t.Fatalf("wrong membership controls for %d people", n)
		}
	}
}

func TestPingSuggestions(t *testing.T) {
	db, token, _ := twoReaders(t)
	addPerson(t, db, "Давид", 1)
	for i := range 21 {
		addPerson(t, db, "Visitor", i+2)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/autocompletable/users"
	webtest.New(t, app, "http://campfire.example").Get(path, 302)
	s := signedIn(t, app, token)
	for _, q := range []string{"0", "-1", "bad", "1&room_id=2", "999"} {
		s.Get(path+"?room_id="+q, 404)
	}
	for _, tc := range []struct {
		query string
		count int
		name  string
	}{
		{"query=дав", 1, "Давид"},
		{"query=visitor", 20, "Visitor"},
		{"room_id=1&filter=ДАВ", 0, ""},
		{"room_id=1&query=keV", 1, "<em>Kevin</em>"},
	} {
		body := s.Get(path+"?"+tc.query, 200).Body.Bytes()
		var rows []struct {
			Value  int64  `json:"value"`
			Name   string `json:"name"`
			Avatar string `json:"avatar_url"`
			Token  string `json:"sgid"`
		}
		if err := json.Unmarshal(body, &rows); err != nil || rows == nil || len(rows) != tc.count {
			t.Fatalf("%s: %v %s", tc.query, err, body)
		}
		for _, r := range rows {
			if r.Value == 0 || r.Name != tc.name || r.Token == "" || !strings.HasPrefix(r.Avatar, "/users/") {
				t.Fatal(tc.query, r)
			}
		}
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	s.Get(path+"?room_id=1", 404)
	if strings.Contains(s.Get("/rooms/directs/new", 200).Body.String(), "Visitor") || !strings.Contains(s.Get("/rooms/directs/new?list=1", 200).Body.String(), "Visitor") {
		t.Fatal("only the fallback should load the directory")
	}
}
