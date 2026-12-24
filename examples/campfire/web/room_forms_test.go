package web_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRoomFormSubmissions(t *testing.T) {
	t.Parallel()
	db, admin, member, _ := roomActors(t)
	records := sqlite.Wrap(db)
	const path = "/rooms/closeds/1"
	const name = `<b title="x">Team & Co</b>`
	form := func(s *webtest.Session, title string, ids ...string) url.Values {
		return url.Values{"authenticity_token": {s.GetToken("/rooms/1")}, "_method": {"PATCH"}, "room[name]": {title}, "user_ids[]": ids}
	}
	member.Post(path, form(member, " "), 403)
	member.Post(path, form(member, "No members"), 403)
	fields := form(admin, name, "2", "999", "2")
	response := admin.Post(path, fields, 422)
	body := response.Body.String()
	for _, want := range []string{`role="alert"`, `action="/rooms/closeds/1"`, `name="_method" type="hidden" value="PATCH"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if !controllertest.HasTag(body, "input", "name", "room[name]", "value", name) || !controllertest.HasTag(body, "input", "value", "2", "checked", "checked") {
		t.Error("lost the submitted name or selection")
	}
	if strings.Contains(body, name) || strings.Contains(body, `value="999"`) || strings.Count(body, ` checked="checked"`) != 1 {
		t.Error("unsafe room name or wrong selection")
	}
	blank := admin.Post(path, form(admin, "   "), 422)
	if !strings.Contains(blank.Body.String(), "Enter a room name.") {
		t.Error("blank name must be reported before missing members")
	}
	empty := admin.Post(path, form(admin, "No members"), 422)
	if !strings.Contains(empty.Body.String(), "Choose at least one person for this room.") {
		t.Error("missing minimum membership requirement")
	}
	if strings.Contains(empty.Body.String(), " checked") || !strings.Contains(empty.Body.String(), `value="No members"`) {
		t.Error("empty selection replaced with previous members")
	}
	for _, ids := range [][]string{{"bad"}, {""}, {"", "1", "2"}, {"1", "0"}, {"1", "9223372036854775808"}} {
		admin.Post(path, form(admin, "Team", ids...), 400)
	}
	for _, names := range [][]string{{"Team", "Other"}, {"Bad\xff"}, {"Bad\x00"}} {
		invalid := form(admin, "Team", "1", "2")
		invalid["room[name]"] = names
		admin.Post(path, invalid, 400)
	}
	for _, key := range []string{"room[name]", "user_ids[]", "other"} {
		admin.Do(webtest.Multipart(t, path, fields, webtest.File{Field: key, Name: "field.txt", Data: []byte("3")}), 400)
	}
	ping := url.Values{"authenticity_token": fields["authenticity_token"], "user_ids[]": {"2"}}
	admin.Do(webtest.Multipart(t, "/rooms/directs", ping, webtest.File{Field: "other", Name: "extra.txt", Data: []byte("3")}), 400)
	ctx := t.Context()
	room, err := chat.Rooms.Find(ctx, records, 1)
	if err != nil || room.Type != chat.Open || room.Name == name {
		t.Fatal(room, err)
	}
	if n, countErr := chat.Memberships.Where(chat.Memberships.RoomID.Eq(1)).Count(ctx, records); countErr != nil || n != 3 {
		t.Fatal(n, countErr)
	}
	fields.Set("authenticity_token", webtest.Token(t, response))
	fields["user_ids[]"] = []string{"1", "2"}
	fields.Set("room[type]", chat.Direct)
	fields.Set("room[id]", "77")
	fields.Set("room[creator_id]", "2")
	admin.Post(path+"?room[name]=Other", fields, 302)
	saved, err := chat.Rooms.Find(ctx, records, 1)
	if err != nil || saved.Name != name || saved.Type != chat.Closed || saved.CreatorID != room.CreatorID {
		t.Fatal(saved, err)
	}
}
