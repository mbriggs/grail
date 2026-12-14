package chat

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"grail/arel"
	"grail/record"
)

// D3 fixture. Compare the actual descriptor with a detached value whose
// associations live behind methods. The production generator is unchanged.
type roomView struct {
	record.Relation[Room]
	ID, CreatorID        arel.Number[Room, int64, pgtype.Numeric, pgtype.Numeric]
	Name, Kind           arel.Text[Room]
	CreatedAt, UpdatedAt arel.Ordered[Room, time.Time]
	MessagesCount        arel.Number[Room, int64, pgtype.Numeric, pgtype.Numeric]
}

func (roomView) Messages() record.Association[Room, Message] { return Rooms.Messages }

var view = roomView{
	Relation: Rooms.Relation, ID: Rooms.ID, CreatorID: Rooms.CreatorID,
	Name: Rooms.Name, Kind: Rooms.Kind, CreatedAt: Rooms.CreatedAt,
	UpdatedAt: Rooms.UpdatedAt, MessagesCount: Rooms.MessagesCount,
}

func roomHandle() roomView { return view }

func TestDetachedTable(t *testing.T) {
	r := roomHandle()
	q := r.Where(r.Kind.Eq("open")).Order(r.Name.Asc(), r.ID.Asc()).Limit(50)
	want := Rooms.Where(Rooms.Kind.Eq("open")).Order(Rooms.Name.Asc(), Rooms.ID.Asc()).Limit(50)
	assertSame := func(a, b arel.Select[Room]) {
		t.Helper()
		x, xs, err := a.Build()
		if err != nil {
			t.Fatal(err)
		}
		y, ys, err := b.Build()
		if err != nil || x != y || !reflect.DeepEqual(xs, ys) {
			t.Fatal(x, xs, y, ys, err)
		}
	}
	assertSame(q.Query(), want.Query())
	r.Name = arel.TextColumn[Room]("changed")
	r.Relation = r.None()
	fresh := roomHandle()
	assertSame(fresh.Order(fresh.Name.Asc()).Query(), Rooms.Order(Rooms.Name.Asc()).Query())
	_ = fresh.Preload(fresh.Messages())
	t.Logf("room descriptor %d bytes, view %d bytes", reflect.TypeOf(Rooms).Size(), reflect.TypeOf(fresh).Size())
}

var roomQuery record.Relation[Room]

func BenchmarkRoomHandles(b *testing.B) {
	b.Run("global", func(b *testing.B) {
		for b.Loop() {
			roomQuery = Rooms.Where(Rooms.Kind.Eq("open")).Order(Rooms.Name.Asc(), Rooms.ID.Asc()).Limit(50)
		}
	})
	b.Run("localCopy", func(b *testing.B) {
		for b.Loop() {
			r := Rooms
			roomQuery = r.Where(r.Kind.Eq("open")).Order(r.Name.Asc(), r.ID.Asc()).Limit(50)
		}
	})
	b.Run("localView", func(b *testing.B) {
		for b.Loop() {
			r := roomHandle()
			roomQuery = r.Where(r.Kind.Eq("open")).Order(r.Name.Asc(), r.ID.Asc()).Limit(50)
		}
	})
}

// Retaining a method value forces its receiver to escape. This measures
// callbacks saved for later, not immediate calls to job.Reference.Load.
func findMessage(ctx context.Context, db record.DB, id int64) (Message, error) {
	return Messages.Find(ctx, db, id)
}

type descriptor[T any] struct{ table T }

func full[T any](table T) descriptor[T] { return descriptor[T]{table} }
func (descriptor[T]) Find(ctx context.Context, db record.DB, id int64) (Message, error) {
	return Messages.Find(ctx, db, id)
}

var finder func(context.Context, record.DB, int64) (Message, error)

func BenchmarkRetainedFinder(b *testing.B) {
	b.Run("function", func(b *testing.B) {
		for b.Loop() {
			finder = findMessage
		}
	})
	b.Run("descriptor", func(b *testing.B) {
		for b.Loop() {
			finder = full(Messages).Find
		}
	})
	b.Run("operations", func(b *testing.B) {
		for b.Loop() {
			finder = Messages.Find
		}
	})
}

// Isolate the additional memory per timeline page once rows have been
// decoded. Real searches can return vectors of very different sizes.
func BenchmarkTimelineRevisions(b *testing.B) {
	for _, n := range []int{0, 8, 64} {
		b.Run(fmt.Sprintf("%d-lexemes", n), func(b *testing.B) {
			var seed Message
			if n > 0 {
				seed.SearchDocument = &pgtype.TSVector{Valid: true, Lexemes: make([]pgtype.TSVectorLexeme, n)}
				for i := range seed.SearchDocument.Lexemes {
					seed.SearchDocument.Lexemes[i].Positions = make([]pgtype.TSVectorPosition, 1)
				}
			}
			page := make([]Message, 50)
			b.ReportAllocs()
			for b.Loop() {
				for i := range page {
					page[i] = seed
					snapshotMessage(&page[i])
				}
			}
			runtime.KeepAlive(page)
		})
	}
}

func TestMessageRevision(t *testing.T) {
	m := Message{SearchDocument: &pgtype.TSVector{Valid: true, Lexemes: []pgtype.TSVectorLexeme{
		{Word: "one", Positions: []pgtype.TSVectorPosition{{Position: 1}}},
		{Word: "two", Positions: []pgtype.TSVectorPosition{{Position: 2}}},
		{Word: "three", Positions: []pgtype.TSVectorPosition{}},
		{Word: "four"},
	}}}
	snapshotMessage(&m)
	if Messages.Diff(m.revision, &m).Any() {
		t.Fatal("snapshot changed nil or empty positions")
	}
	m.SearchDocument.Lexemes[0].Positions[0].Position = 7
	m.SearchDocument.Lexemes[1].Word = "edit"
	terms := m.revision.SearchDocument.Lexemes
	if terms[0].Positions[0].Position != 1 || terms[1].Word != "two" || cap(terms[0].Positions) != 1 {
		t.Fatal(terms)
	}
}
