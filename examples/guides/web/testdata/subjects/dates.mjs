import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("dates",11))
  sh(code("grail generate"))
  write("domain/zone.go",code("package domain")+"\n"+code("func Clock"))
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
  edit("domain/event/input.go","row.StartsAt = in.StartsAt",code("domain.Moment(in"))
  const controller="web/controllers/events/events_controller.go"
  const [forms,editable]=code("func (c *EventsController) editable").split("\n\n")
  edit(controller,'var eventForms = web.FormPages("events", (*EventsController).find, eventFields)',forms)
  write(controller,read(controller)+"\n"+editable)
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
	if !domain.Moment(domain.Clock(start)).Equal(start) {
		t.Fatal(domain.Clock(start))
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
	webtest.AssertControlValue(t, ada.Get(path+"/edit", 200), "event[starts_at]", "2030-07-01T20:00:00")
}
`)
  sh("gofmt -w domain web && grail lint && go vet ./... && go test -count=1 -v ./domain/tries ./web -run 'TestDayWith|TestSteps|TestEventDates'")
  sh("TZ=Asia/Tokyo go test -count=1 ./domain/tries ./web -run 'TestDayWith|TestSteps|TestEventDates'")
}
