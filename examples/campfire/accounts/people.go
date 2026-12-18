package accounts

import (
	"context"
	"database/sql"
	"strings"
)

type Person struct {
	ID                           int64
	Name, Bio, Email, AvatarPath string
	Banned, CanBan, Self         bool
	Admin, Manage                bool
	Bot, Departed                bool
}

func UserTitle(name, bio string) string {
	if strings.TrimSpace(bio) == "" {
		return name
	}
	if strings.TrimSpace(name) == "" {
		return bio
	}
	return name + " – " + bio
}

// A request can lose privileges after authentication, but cannot gain them.
const directoryFrom = `
 FROM users u JOIN (
   SELECT id, ? AND role='administrator' AS admin FROM users WHERE id=? AND status='active'
 ) viewer ON true`
const directoryMember = `u.role<>'bot' AND (u.status='active' OR (u.status='banned' AND viewer.admin))`

type PeoplePage struct {
	Admins, Members []Person
	Page, Next      int64
}

func (p PeoplePage) HasAdmins() bool  { return len(p.Admins) > 0 }
func (p PeoplePage) HasMembers() bool { return len(p.Members) > 0 }

func (v Viewer) People(ctx context.Context, db *sql.DB, page int64) (PeoplePage, error) {
	const size = 500
	// Count only members towards the page size. Read both groups from one
	// snapshot so a concurrent role change cannot duplicate or hide a user.
	rows, err := db.QueryContext(ctx, `WITH visible AS (
 SELECT u.id,u.name,u.role,u.status='banned' AS banned,
        viewer.admin AND viewer.id<>u.id AND u.status='active' AS manage`+directoryFrom+" WHERE "+directoryMember+`
), members AS (
 SELECT * FROM visible WHERE role='member' ORDER BY lower(name),id LIMIT ? OFFSET ?
)
SELECT u.id,u.name,banned,role='administrator',manage,`+AvatarFields+` FROM (
 SELECT * FROM visible WHERE role='administrator' AND ?=1
 UNION ALL SELECT * FROM members
) u`+AvatarJoins+` ORDER BY role,lower(name),u.id`, v.Administrator, v.UserID, size+1, (page-1)*size, page)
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
		var avatar AvatarLink
		if err := rows.Scan(&person.ID, &person.Name, &person.Banned, &person.Admin, &person.Manage, &avatar.Secret, &avatar.Version); err != nil {
			return PeoplePage{}, err
		}
		person.Self = person.ID == v.UserID
		person.AvatarPath, err = avatar.Path(person.ID, person.Name)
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

func (v Viewer) Person(ctx context.Context, db *sql.DB, id int64) (Person, error) {
	var p Person
	var avatar AvatarLink
	// Message avatars link to bots even after removal. Keep them out of the
	// account directory and never expose human account details or controls.
	err := db.QueryRowContext(ctx, `SELECT u.id,u.name,CASE WHEN u.role='bot' THEN '' ELSE u.bio END,
 CASE WHEN viewer.admin AND u.role<>'bot' THEN coalesce(u.email_address,'') ELSE '' END,
 u.status='banned',viewer.admin AND u.role<>'bot' AND u.id<>viewer.id,u.id=viewer.id,
 u.role='bot',u.status='deactivated',`+AvatarFields+directoryFrom+AvatarJoins+` WHERE u.id=? AND (`+directoryMember+`
 OR (u.role='bot' AND u.status IN ('active','deactivated')))`, v.Administrator, v.UserID, id).
		Scan(&p.ID, &p.Name, &p.Bio, &p.Email, &p.Banned, &p.CanBan, &p.Self, &p.Bot, &p.Departed, &avatar.Secret, &avatar.Version)
	if err == nil {
		p.AvatarPath, err = avatar.Path(p.ID, p.Name)
	}
	return p, err
}

func FirstName(name string) string {
	if words := strings.Fields(name); len(words) > 0 {
		return words[0]
	}
	return ""
}
