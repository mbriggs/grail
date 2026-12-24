package web_test

import (
	"html/template"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

func TestTimestampForm(t *testing.T) {
	type visit struct {
		End   *time.Time `db:"end" form:"end" control:"timestamp" label:"End (UTC)"`
		Start time.Time  `db:"start" form:"start" control:"timestamp" label:"Start (UTC)"`
	}
	bind := web.RecordForm[visit, visit]("visit")
	paths := web.Paths("/visits")
	stamp := time.Date(2024, 2, 29, 7, 20, 0, 0, time.FixedZone("Local", -3600))
	end := stamp.Add(123456 * time.Microsecond)
	old := visit{Start: stamp, End: &end}
	f, in := bind(paths.Form(2), old, nil)
	check := func(field web.Field, native bool, value string) {
		t.Helper()
		own, err := field.Control()
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(field.Name, "visit["), "]")
		built, err := (&web.Controller{}).Helpers().FieldsForBlock(f, web.FieldsOptions{}, func(b web.FormBuilder) (template.HTML, error) { return b.Control(name) })
		if err != nil {
			t.Fatal(err)
		}
		for _, html := range []template.HTML{own, built} {
			if strings.Contains(string(html), `type="datetime-local"`) != native || !strings.Contains(string(html), `value="`+value+`"`) {
				t.Fatal(html)
			}
		}
	}
	check(f.Fields[0], false, "2024-02-29T08:20:00.123456")
	check(f.Fields[1], true, "2024-02-29T08:20:00")
	if in.End == old.End || in.End == nil || *in.End != end || in.Start != stamp {
		t.Fatal(in)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	r.PostForm = url.Values{"visit[start]": {"2024-02-29T08:20"}, "visit[end]": {""}}
	f, in = bind(paths.Form(2), old, r)
	if !f.OK() || in.End != nil || in.Start != stamp.UTC() {
		t.Fatal(f, in)
	}
	r.PostForm.Set("visit[start]", "2024-02-30T01:00")
	f, _ = bind(paths.Form(2), old, r)
	if f.OK() || len(f.Issues) != 1 || f.Issues[0].Code != "invalid_timestamp" {
		t.Fatal(f)
	}
	check(f.Fields[1], false, "2024-02-30T01:00")
	r.PostForm = url.Values{"visit[start]": {"2024-02-29T08:20:00"}, "visit[end]": {"2024-02-29T08:30:00.123"}}
	f, in = bind(paths.Form(2), old, r)
	if !f.OK() || in.End == nil || *in.End != stamp.UTC().Add(10*time.Minute+123*time.Millisecond) || in.Start != stamp.UTC() {
		t.Fatal(in)
	}
	check(f.Fields[0], true, "2024-02-29T08:30:00.123")
	check(f.Fields[1], true, "2024-02-29T08:20:00")
}
