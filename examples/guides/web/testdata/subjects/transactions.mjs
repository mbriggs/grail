import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration,sql}=tools(app,run)
  const code=pick(chapter("transactions",14))

  sh("grail generate scaffold Event name:string seats_left:integer && grail generate model Booking event:references name:string")
  sh("grail db:migrate")
  const book=code("func Book(")
  const counted=book.match(/\t\tif _, err := Events\.UpdateCounters[^]*?\n\t\t}\n/)[0]
  write("domain/book.go",`package domain

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

var ErrSoldOut = errors.New("sold out")
var seatsSold atomic.Int64

type Report struct {
	Events []Event
	Booked int64
}

${book.replace(counted,code("free := Events").replace(/^/gm,"\t\t")+code("tx.AfterCommit").replace("return err","return Booking{}, err"))}
${book.replace("func Book(","func naiveBook(")}
func Sold() int64 { return seatsSold.Load() }

func BookTogether(ctx context.Context, db record.DB, eventID int64, names ...string) error {
	${code("for _, name := range names")}	return err
}

func BookAgain(ctx context.Context, db record.DB, eventID int64, name string) (Booking, error) {
	${code("record.IsRetryable(err)")}	return booking, err
}

func ReadReport(ctx context.Context, db record.DB) (Report, error) {
	${code("sqlite.Snapshot(ctx, db")}	return report, err
}

func lock(ctx context.Context, tx record.Tx, eventID int64) (*Event, error) {
	${code("ForUpdate()")}	return event, err
}

var _ = lock
var _ = naiveBook
`)
  write("domain/tries/book_test.go",`package tries

import (
	"errors"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/record"
)

${code("func TestBookTogether")}
func TestBook(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	e := domain.Events
	event, err := e.Create(ctx, db, e.Name.Set("Concert"), e.SeatsLeft.Set(2))
	if err != nil {
		t.Fatal(err)
	}
	before := domain.Sold()
	if err := domain.BookTogether(ctx, db, event.ID, "Ada", "Ben", "Cy"); !errors.Is(err, domain.ErrSoldOut) || domain.Sold() != before {
		t.Fatal(err, domain.Sold())
	}
	if err := domain.BookTogether(ctx, db, event.ID, "Ada"); err != nil || domain.Sold() != before+1 {
		t.Fatal(err, domain.Sold())
	}
	if _, err := domain.BookAgain(ctx, db, event.ID, "Ben"); err != nil {
		t.Fatal(err)
	}
	// An ignored error undoes only its own part.
	err = db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := domain.Book(ctx, tx, event.ID, "Cy"); !errors.Is(err, domain.ErrSoldOut) {
			t.Error(err)
		}
		_, err := e.Create(ctx, tx, e.Name.Set("Talk"), e.SeatsLeft.Set(9))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := domain.ReadReport(ctx, db)
	if err != nil || len(report.Events) != 2 || report.Booked != 2 || report.Events[0].SeatsLeft != 0 {
		t.Fatal(report, err)
	}
	err = db.Transaction(ctx, func(tx record.Tx) error {
		_, err := e.Where(e.ID.Eq(event.ID)).ForUpdate().Take(ctx, tx)
		return err
	})
	if err == nil {
		t.Fatal("SQLite took a row lock")
	}
}
`)
  sh("gofmt -w domain && go vet ./domain/... && go test -count=1 -v ./domain/tries -run 'TestBook'")

  // A version for a form that was generated without one.
  sh("grail generate migration AddLockVersionToEvents")
  const file=migration("add_lock_version_to_events")
  const divider=read(file).split("\n").find(line=>line.startsWith("----"))
  write(file,code("ADD COLUMN lock_version")+"\n"+divider+"\n\nALTER TABLE events DROP COLUMN lock_version;\n")
  sh("grail db:migrate")
  const input="domain/event/input.go", controller="web/controllers/events/events_controller.go"
  edit(input,"db record.DB, id int64)","db record.DB, id int64, version int64)")
  edit(input,"next := in.apply(*row)",code("row.LockVersion != version")+"\t\tnext := in.apply(*row)")
  edit(controller,"(*EventsController).find, eventFields)","(*EventsController).find, eventFields).WithConflict(record.ErrStale)")
  write(controller,read(controller).replace(/Update:(\s+)web\.WithID/,"Update:$1web.WithVersion").replace(/Destroy:(\s+)web\.WithID/,"Destroy:$1web.WithVersion"))
  edit(controller,"c.save(ctx, 0)","c.save(ctx, 0, 0)")
  edit(controller,"save(ctx context.Context, id int64)","save(ctx context.Context, id int64, version int64)")
  edit(controller,"Destroy(ctx context.Context, id int64)","Destroy(ctx context.Context, id int64, version int64)")
  edit(controller,"Events.Destroy(ctx, c.DB, id)","Events.Destroy(ctx, c.DB, id, version)")
  edit(controller,"in.Save(ctx, c.DB, id)","in.Save(ctx, c.DB, id, version)")
  edit(controller,"domain.Event{}, c.Request","domain.Event{LockVersion: version}, c.Request")
  write("web/views/events/edit.html.grail","<h2>Edit event</h2>\n"+code("data.Stale"))
  edit("web/views/events/show.html.grail",'{{ ButtonTo("Delete event", view.Paths.Show(data.ID), method: "delete") }}\n',code('method: "delete"'))
  sh("grail lint && go vet ./...")
  write("web/event_version_test.go",`package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestEventVersion(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	event := url.Values{"event[name]": {"Concert"}, "event[seats_left]": {"5"}}
	path := ada.Submit("/events/new", "/events", event, 303).Header().Get("Location")
	old := ada.Get(path+"/edit", 200)
	webtest.AssertControlValue(t, old, "version", "0")
	event.Set("version", "0")
	event.Set("event[name]", "Recital")
	event.Set("_method", "patch")
	ada.Submit(path+"/edit", path, event, 303)
	event.Set("event[name]", "Late")
	stale := ada.Submit(path+"/edit", path, event, 409)
	webtest.AssertControlValue(t, stale, "event[name]", "Late")
	webtest.AssertText(t, stale, "Review the latest version")
	webtest.AssertText(t, ada.Get(path, 200), "Recital")
	ada.Press(path, "Delete event", nil, 303)
	ada.Get(path, 404)
}
`)
  sh("go test -count=1 -v ./web -run '^TestEventVersion$'")
}
