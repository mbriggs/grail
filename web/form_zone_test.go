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

type concert struct {
	Doors *time.Time `db:"doors" form:"doors" control:"timestamp" label:"Doors (UTC)"`
	Start time.Time  `db:"start" form:"start" control:"timestamp" label:"Starts at (UTC)"`
	Name  string     `db:"name" form:"name" label:"Name"`
	Day   time.Time  `db:"day" form:"day" label:"Day"`
}

func location(t *testing.T, name string) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func moment(t *testing.T, text string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC()
}

// What an edit page shows comes back as the same moment, whatever the clocks do.
func TestFormZoneRoundTrip(t *testing.T) {
	bind := web.RecordForm[concert, concert]("concert")
	day := time.Date(2025, 11, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ zone, at, shown string }{
		{"America/Toronto", "2025-07-01T23:30:00Z", "2025-07-01T19:30:00"},
		{"America/Toronto", "2025-11-02T05:30:00Z", "2025-11-02T01:30:00-04:00"},
		{"America/Toronto", "2025-11-02T06:30:00Z", "2025-11-02T01:30:00-05:00"},
		{"America/Toronto", "2025-11-02T07:00:00Z", "2025-11-02T02:00:00"},
		{"America/Toronto", "2025-07-01T23:30:00.123456Z", "2025-07-01T19:30:00.123456"},
		{"America/Toronto", "0001-01-01T03:00:00Z", "0001-01-01T03:00:00Z"},
		{"America/Toronto", "1880-06-01T12:00:00Z", "1880-06-01T06:42:28"},
		{"Etc/GMT+5", "0001-01-01T03:00:00Z", "0001-01-01T03:00:00Z"},
		{"Asia/Tokyo", "9999-12-31T23:00:00Z", "9999-12-31T23:00:00Z"},
		{"Europe/Paris", "1911-03-10T23:55:39Z", "1911-03-10T23:55:39Z"},
		{"Europe/London", "2025-10-26T00:30:00Z", "2025-10-26T01:30:00+01:00"},
		{"Europe/London", "2025-10-26T01:30:00Z", "2025-10-26T01:30:00Z"},
		{"Australia/Lord_Howe", "2025-04-05T15:15:00Z", "2025-04-06T01:45:00+10:30"},
		{"Pacific/Apia", "2011-12-30T10:30:00Z", "2011-12-31T00:30:00"},
		{"UTC", "2025-11-02T05:30:00Z", "2025-11-02T05:30:00"},
	} {
		at := moment(t, tc.at)
		target := web.Paths("/concerts").Form(4).WithZone(location(t, tc.zone))
		f, _ := bind(target, concert{Doors: &at, Start: at, Name: "Ada", Day: day}, nil)
		sent := url.Values{}
		for _, field := range f.Fields {
			sent.Set(field.Name, field.Value)
		}
		if f.Fields[0].Value != tc.shown || f.Fields[1].Value != tc.shown || f.Fields[3].Value != "2025-11-02" {
			t.Errorf("%s in %s shows %q, want %q", tc.at, tc.zone, f.Fields[1].Value, tc.shown)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
		r.PostForm = sent
		f, in := bind(target, concert{}, r)
		if !f.OK() || in.Start != at || in.Doors == nil || *in.Doors != at || in.Day != day {
			t.Errorf("%s in %s came back as %v: %v", tc.at, tc.zone, in, f.Issues)
		}
	}
}

func TestFormZoneInput(t *testing.T) {
	bind := web.RecordForm[concert, concert]("concert")
	for _, tc := range []struct{ zone, typed, at, code, message string }{
		{"America/Toronto", "2025-07-01T19:30", "2025-07-01T23:30:00Z", "", ""},
		{"America/Toronto", "2025-07-01T19:30:00Z", "2025-07-01T19:30:00Z", "", ""},
		{"America/Toronto", "2025-07-01T19:30:00+02:00", "2025-07-01T17:30:00Z", "", ""},
		{"America/Toronto", "2025-03-09T02:30", "", "skipped_time", "The clocks skip this time. Choose another."},
		{"Pacific/Apia", "2011-12-30T12:00", "", "skipped_time", ""},
		{"America/Toronto", "2025-11-02T01:30", "", "repeated_time", "Enter 2025-11-02T01:30:00-04:00 for the first or 2025-11-02T01:30:00-05:00 for the second."},
		{"Europe/London", "2025-10-26T01:30", "", "repeated_time", "Enter 2025-10-26T01:30:00+01:00 for the first or 2025-10-26T01:30:00Z for the second."},
		{"America/Toronto", "tomorrow", "", "invalid_timestamp", "Enter a date and time in America/Toronto (YYYY-MM-DDTHH:MM)"},
		{"America/Toronto", "", "", "invalid_timestamp", ""},
		{"America/Toronto", "9999-12-31T23:30", "", "invalid_timestamp", "between the years"},
		{"UTC", "tomorrow", "", "invalid_timestamp", "Enter a UTC date and time"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
		r.PostForm = url.Values{"concert[doors]": {tc.typed}, "concert[start]": {tc.typed}, "concert[name]": {""}, "concert[day]": {"2025-11-02"}}
		f, in := bind(web.Paths("/concerts").Form(0).WithZone(location(t, tc.zone)), concert{}, r)
		if tc.code == "" {
			if at := moment(t, tc.at); !f.OK() || in.Start != at || *in.Doors != at {
				t.Errorf("%s in %s: %v %v", tc.typed, tc.zone, in, f.Issues)
			}
			continue
		}
		want := 2
		if tc.typed == "" {
			want = 1 // An optional time may stay empty.
		}
		if f.OK() || len(f.Issues) != want || f.Fields[1].Value != tc.typed {
			t.Errorf("%s in %s: %v", tc.typed, tc.zone, f.Issues)
			continue
		}
		for _, issue := range f.Issues {
			if issue.Code != tc.code || !strings.Contains(issue.Message, tc.message) {
				t.Errorf("%s in %s: %v", tc.typed, tc.zone, issue)
			}
		}
	}
}

func TestFormZoneLabel(t *testing.T) {
	bind := web.RecordForm[concert, concert]("concert")
	label := func(target web.FormTarget) string {
		f, _ := bind(target, concert{}, nil)
		if got, want := f.Fields[0].Label, strings.Replace(f.Fields[1].Label, "Starts at", "Doors", 1); got != want {
			t.Errorf("the optional field says %q, want %q", got, want)
		}
		return f.Fields[1].Label
	}
	plain := web.Paths("/concerts").Form(0)
	for want, target := range map[string]web.FormTarget{
		"Starts at (UTC)":             plain,
		"Starts at (America/Toronto)": plain.WithZone(location(t, "America/Toronto")),
		"Starts at":                   plain.WithZone(time.FixedZone("", 3600)),
	} {
		if got := label(target); got != want {
			t.Errorf("label %q, want %q", got, want)
		}
	}
	if got := label(plain.WithZone(time.UTC)); got != "Starts at (UTC)" {
		t.Error(got)
	}
}

func TestChildRecordZone(t *testing.T) {
	type slot struct {
		ID    int64     `db:"id"`
		Start time.Time `db:"start" form:"start" control:"timestamp" label:"Start (UTC)"`
	}
	plan := web.ChildRecordForm[slot, slot](web.ChildOptions{Name: "slots", Limit: 5})
	zoned := plan.WithZone(location(t, "America/Toronto"))
	old := []slot{{ID: 7, Start: moment(t, "2025-07-01T23:30:00Z")}}
	rows, err := zoned.Parse("event", old, nil, nil)
	if err != nil || len(rows) != 1 || rows[0].Form.Fields[0].Value != "2025-07-01T19:30:00" || rows[0].Form.Fields[0].Label != "Start (America/Toronto)" {
		t.Fatal(rows, err)
	}
	for typed, want := range map[string]string{"2025-07-01T19:30": "", "2025-07-01T20:30": "2025-07-02T00:30:00Z"} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
		r.PostForm = url.Values{"event[0][id]": {"7"}, "event[0][start]": {typed}}
		rows, err = zoned.Parse("event", old, r, nil)
		if err != nil || len(rows) != 1 || rows[0].Changed != (want != "") || want != "" && rows[0].Input.Start != moment(t, want) {
			t.Error(typed, rows, err)
		}
	}
	rows, err = plan.Parse("event", old, nil, nil)
	if err != nil || rows[0].Form.Fields[0].Value != "2025-07-01T23:30:00" {
		t.Fatal("changed the shared plan", rows, err)
	}
}

// The message asks for an offset, which a browser's own picker can't take.
func TestRepeatedTimeIsText(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	r.PostForm = url.Values{"concert[start]": {"2025-11-02T01:30"}, "concert[name]": {""}, "concert[day]": {"2025-11-02"}}
	target := web.Paths("/concerts").Form(0).WithZone(location(t, "America/Toronto"))
	f, _ := web.RecordForm[concert, concert]("concert")(target, concert{}, r)
	html, err := (&web.Controller{}).Helpers().FieldsForBlock(f, web.FieldsOptions{}, func(b web.FormBuilder) (template.HTML, error) {
		return b.DatetimeLocalField("start")
	})
	if err != nil || !strings.Contains(string(html), `type="text"`) || !strings.Contains(string(html), `value="2025-11-02T01:30"`) {
		t.Error(html, err)
	}
	if f.Fields[0].Error == "" || strings.Contains(f.Fields[0].Error, "UTC") {
		t.Errorf("a field that was left out says %q", f.Fields[0].Error)
	}
}
