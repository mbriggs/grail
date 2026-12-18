package chat

import (
	"context"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"golang.org/x/text/cases"
)

const directoryPageSize = 20

type Person struct {
	ID   int64
	Name string
}

// With a room filter, check the viewer in the same statement that returns
// candidates. No membership row for the viewer also means no suggestions.
func (u User) SuggestPeople(ctx context.Context, db record.DB, room int64, filter string, page int) ([]Person, error) {
	if !validText(filter) || len(filter) > 1024 || page < 1 || page > math.MaxInt/directoryPageSize {
		return nil, ErrSearch
	}
	users := Users.Where(Users.Status.Eq("active"))
	if room != 0 {
		rooms := u.AccessibleRooms().Where(Rooms.ID.Eq(room))
		members := Memberships.Where(Memberships.RoomID.InQuery(Rooms.ID.SelectFrom(rooms)))
		users = users.Where(Users.ID.InQuery(Memberships.UserID.SelectFrom(members)))
	}
	people, err := directoryPage(ctx, db, users, filter, page)
	if err != nil || len(people) > 0 || room == 0 {
		return people, err
	}
	ok, err := u.AccessibleRooms().Where(Rooms.ID.Eq(room)).Exists(ctx, db)
	if err == nil && !ok {
		return nil, pgx.ErrNoRows
	}
	return people, err
}

// PostgreSQL 14 and C-locale databases cannot reliably fold names such
// as Straße and ДАВИД. Stream only IDs and names until the page is full.
func directoryPage(ctx context.Context, db record.DB, users record.Relation[User], filter string, page int) ([]Person, error) {
	skip := (page - 1) * directoryPageSize
	q := users.Query().Project(Users.ID, Users.Name).Order(Users.Name.Lower().Asc(), Users.ID.Asc())
	if filter == "" {
		q = q.Offset(skip).Limit(directoryPageSize)
		skip = 0
	}
	sql, args, err := q.Build()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fold := cases.Fold()
	needle := fold.String(filter)
	people := make([]Person, 0, directoryPageSize)
	for rows.Next() {
		var person Person
		if err := rows.Scan(&person.ID, &person.Name); err != nil {
			return nil, err
		}
		if needle != "" && !strings.Contains(fold.String(person.Name), needle) {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		people = append(people, person)
		if len(people) == directoryPageSize {
			break
		}
	}
	return people, rows.Err()
}
