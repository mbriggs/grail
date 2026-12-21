package accounts

import (
	"context"
	"database/sql"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
)

type Person struct {
	Name, Bio, Email, AvatarPath string
	ID                           int64
	Banned, CanBan, Self         bool
	Admin, Manage                bool
	Bot, Departed, CanTransfer   bool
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

type PeoplePage struct {
	Admins, Members []Person
	Page, Next      int64
}

func (v Viewer) People(ctx context.Context, db *sql.DB, page int32, includeAdmins bool) (PeoplePage, error) {
	const size = 500
	// Count only members towards the page size. Read both groups from one
	// snapshot so a concurrent role change cannot duplicate or hide a user.
	result := PeoplePage{Page: int64(page)}
	err := directoryPage(ctx, sqlite.Wrap(db), v.Administrator, v.UserID, size+1, int64(page-1)*size, includeAdmins, func(row directoryPageRow) error {
		if len(result.Members) == size {
			result.Next = result.Page + 1
			return nil
		}
		person := Person{ID: row.ID, Name: row.Name, Banned: row.Banned, Admin: row.Admin, Manage: row.Manage, Self: row.ID == v.UserID}
		avatar := NewAvatarLink(row.Secret, row.Version)
		var err error
		person.AvatarPath, err = avatar.Path(person.ID, person.Name)
		if err != nil {
			return err
		}
		if person.Admin {
			result.Admins = append(result.Admins, person)
		} else {
			result.Members = append(result.Members, person)
		}
		return nil
	})
	if err != nil {
		return PeoplePage{}, err
	}
	return result, nil
}

func (v Viewer) Person(ctx context.Context, db *sql.DB, id int64) (Person, error) {
	// A retained message still links to its author. Departed users and
	// bots have a portrait but no contact details or account controls.
	row, err := directoryPerson(ctx, sqlite.Wrap(db), v.Administrator, v.UserID, id)
	if err != nil {
		return Person{}, err
	}
	p := Person{ID: row.ID, Name: row.Name, Bot: row.Bot, Departed: row.Departed, Banned: row.Banned, Self: row.Self, Bio: row.Bio, Email: row.Email}
	manage := row.Admin && !p.Bot && !p.Departed
	p.CanBan = manage && !p.Self
	p.CanTransfer = manage && !p.Banned
	p.AvatarPath, err = NewAvatarLink(row.Secret, row.Version).Path(p.ID, p.Name)
	return p, err
}

func FirstName(name string) string {
	if words := strings.Fields(name); len(words) > 0 {
		return words[0]
	}
	return ""
}
