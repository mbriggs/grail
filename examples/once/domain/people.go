package domain

import (
	"context"
	"database/sql"
)

type Person struct {
	ID                   int64
	Name, Bio, Email     string
	Banned, CanBan, Self bool
}

const visiblePeople = `
 FROM users u JOIN users viewer ON viewer.id=? AND viewer.status='active'
 WHERE u.role<>'bot' AND (u.status='active' OR (u.status='banned' AND viewer.role='administrator'))`

type PeoplePage struct {
	People []Person
	Next   int64
}

func People(ctx context.Context, db *sql.DB, viewer, page int64) (PeoplePage, error) {
	const size = 500
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name,u.status='banned'`+visiblePeople+
		" ORDER BY lower(u.name),u.id LIMIT ? OFFSET ?", viewer, size+1, (page-1)*size)
	if err != nil {
		return PeoplePage{}, err
	}
	defer rows.Close()
	var result PeoplePage
	for rows.Next() {
		if len(result.People) == size {
			result.Next = page + 1
			break
		}
		var person Person
		if err := rows.Scan(&person.ID, &person.Name, &person.Banned); err != nil {
			return PeoplePage{}, err
		}
		result.People = append(result.People, person)
	}
	return result, rows.Err()
}

func PersonFor(ctx context.Context, db *sql.DB, viewer, id int64) (Person, error) {
	var p Person
	err := db.QueryRowContext(ctx, `SELECT u.id,u.name,u.bio,
 CASE WHEN viewer.role='administrator' THEN u.email_address ELSE '' END,
 u.status='banned',viewer.role='administrator' AND u.id<>viewer.id,u.id=viewer.id`+visiblePeople+" AND u.id=?", viewer, id).
		Scan(&p.ID, &p.Name, &p.Bio, &p.Email, &p.Banned, &p.CanBan, &p.Self)
	return p, err
}
