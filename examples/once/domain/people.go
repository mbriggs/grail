package domain

import (
	"context"
	"database/sql"
)

type Person struct {
	ID                           int64
	Name, Bio, Email, AvatarPath string
	Banned, CanBan, Self         bool
	Admin, Manage                bool
}

const peopleFrom = `
 FROM users u JOIN users viewer ON viewer.id=? AND viewer.status='active'`
const visiblePeople = ` WHERE u.role<>'bot' AND (u.status='active' OR (u.status='banned' AND viewer.role='administrator'))`

type PeoplePage struct {
	Admins, Members []Person
	Page, Next      int64
}

func (p PeoplePage) HasAdmins() bool  { return len(p.Admins) > 0 }
func (p PeoplePage) HasMembers() bool { return len(p.Members) > 0 }

func People(ctx context.Context, db *sql.DB, viewer, page int64) (PeoplePage, error) {
	const size = 500
	// Count only members towards the page size. Read both groups from one
	// snapshot so a concurrent role change cannot duplicate or hide a user.
	rows, err := db.QueryContext(ctx, `WITH visible AS (
 SELECT u.id,u.name,u.role,u.status='banned' AS banned,
        viewer.role='administrator' AND viewer.id<>u.id AND u.status='active' AS manage`+peopleFrom+visiblePeople+`
), members AS (
 SELECT * FROM visible WHERE role='member' ORDER BY lower(name),id LIMIT ? OFFSET ?
)
SELECT u.id,u.name,banned,role='administrator',manage,`+avatarFields+` FROM (
 SELECT * FROM visible WHERE role='administrator' AND ?=1
 UNION ALL SELECT * FROM members
) u`+avatarJoins+` ORDER BY role,lower(name),u.id`, viewer, size+1, (page-1)*size, page)
	if err != nil {
		return PeoplePage{}, err
	}
	defer rows.Close()
	result := PeoplePage{Page: page}
	for rows.Next() {
		if len(result.Members) == size {
			result.Next = page + 1
			break
		}
		var person Person
		var avatar avatarLink
		if err := rows.Scan(&person.ID, &person.Name, &person.Banned, &person.Admin, &person.Manage, &avatar.secret, &avatar.version); err != nil {
			return PeoplePage{}, err
		}
		person.Self = person.ID == viewer
		person.AvatarPath, err = avatar.path(person.ID, person.Name)
		if err != nil {
			return PeoplePage{}, err
		}
		if person.Admin {
			result.Admins = append(result.Admins, person)
		} else {
			result.Members = append(result.Members, person)
		}
	}
	return result, rows.Err()
}

func PersonFor(ctx context.Context, db *sql.DB, viewer, id int64) (Person, error) {
	var p Person
	var avatar avatarLink
	err := db.QueryRowContext(ctx, `SELECT u.id,u.name,u.bio,
 CASE WHEN viewer.role='administrator' THEN coalesce(u.email_address,'') ELSE '' END,
 u.status='banned',viewer.role='administrator' AND u.id<>viewer.id,u.id=viewer.id,`+avatarFields+peopleFrom+avatarJoins+visiblePeople+" AND u.id=?", viewer, id).
		Scan(&p.ID, &p.Name, &p.Bio, &p.Email, &p.Banned, &p.CanBan, &p.Self, &avatar.secret, &avatar.version)
	if err == nil {
		p.AvatarPath, err = avatar.path(p.ID, p.Name)
	}
	return p, err
}
