import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("dates",9))
  sh(code("grail generate"))
  write("domain/zone.go",code("package domain"))
  write("domain/event_days.go",`package domain

import (
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/record"
)

${code("func EventsOn")}
func Reminder(event Event) (time.Time, error) {
	${code("calendar.Weeks(1)")}	return reminder, err
}
`)
  const controller="web/controllers/events/events_controller.go"
  write(controller,read(controller)+"\n"+code("EventsController) Form(id int64)"))
  write("web/views/events/show.html.grail",read("web/views/events/show.html.grail")+code("TimeTag(data.Local()"))
  write("domain/tries/dates_test.go",`package tries

import (
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/calendar"
)

${code("func TestDayWithSummerTime")}
func TestSteps(t *testing.T) {
	start := time.Date(2025, time.November, 1, 9, 0, 0, 0, domain.Zone)
	day, err := calendar.Days(1).Since(start)
	month, err2 := calendar.Months(1).Since(start)
	if err != nil || err2 != nil || day.Hour() != 9 || start.Add(24*time.Hour).Hour() != 8 || month.Day() != 1 || month.Hour() != 9 {
		t.Fatal(day, month, err, err2)
	}
	event := domain.Event{StartsAt: start.UTC()}
	reminder, err := domain.Reminder(event)
	if err != nil || reminder.Format("Jan 2 15:04") != "Oct 25 07:00" {
		t.Fatal(reminder, err)
	}
	last := calendar.StartOfDay(2025, time.November, 31, domain.Zone)
	if last.Format(time.DateOnly) != "2025-12-01" {
		t.Fatal(last) // EventsOn asks for the day after the last one.
	}
}
`)
  write("web/event_dates_test.go",`package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestEventDates(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	event := url.Values{"event[name]": {"Concert"}, "event[starts_at]": {"2030-07-01T20:00"}, "event[on_day]": {"2030-07-01"}}
	path := ada.Submit("/events/new", "/events", event, 303).Header().Get("Location")
	show := ada.Get(path, 200)
	webtest.AssertText(t, show, "Monday, July 1 at 20:00 EDT")
	webtest.AssertText(t, show, "July 1, 2030")
	webtest.AssertText(t, show, "2030-07-02T00:00:00Z")
	edit := ada.Get(path+"/edit", 200)
	webtest.AssertControlValue(t, edit, "event[starts_at]", "2030-07-01T20:00:00")
	webtest.AssertText(t, edit, "Starts at (America/Toronto)")
	event.Set("event[starts_at]", "2030-03-10T02:30")
	webtest.AssertText(t, ada.Submit("/events/new", "/events", event, 422), "The clocks skip this time. Choose another.")
	event.Set("event[starts_at]", "2030-11-03T01:30")
	webtest.AssertText(t, ada.Submit("/events/new", "/events", event, 422), "The clocks show this time twice. Enter 2030-11-03T01:30:00-04:00 for the first or 2030-11-03T01:30:00-05:00 for the second.")
	event.Set("event[starts_at]", "2030-11-03T01:30:00-05:00")
	late := ada.Submit("/events/new", "/events", event, 303).Header().Get("Location")
	webtest.AssertText(t, ada.Get(late, 200), "2030-11-03T06:30:00Z")
	webtest.AssertControlValue(t, ada.Get(late+"/edit", 200), "event[starts_at]", "2030-11-03T01:30:00-05:00")
}
`)
  sh("gofmt -w domain web && grail lint && go vet ./... && go test -count=1 -v ./domain/tries ./web -run 'TestDayWith|TestSteps|TestEvent'")
  sh("TZ=Asia/Tokyo go test -count=1 ./domain/tries ./web -run 'TestDayWith|TestSteps|TestEventDates'")
}
