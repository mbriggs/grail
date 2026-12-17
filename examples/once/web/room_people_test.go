package web_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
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
