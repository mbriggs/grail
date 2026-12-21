package pg_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Member.sponsor_club from Rails has_one_through_associations_test, with
// a second sponsorable sharing the member ID and a member without a sponsor.
const sponsorSetup = `
CREATE TEMP TABLE members(id int PRIMARY KEY);
CREATE TEMP TABLE teams(id int PRIMARY KEY);
CREATE TEMP TABLE clubs(id int PRIMARY KEY);
CREATE TEMP TABLE sponsors(id int PRIMARY KEY, sponsorable_type text NOT NULL,
 sponsorable_id int NOT NULL, club_id int REFERENCES clubs, UNIQUE(sponsorable_type,sponsorable_id));
CREATE TEMP TABLE removals(id serial PRIMARY KEY, sponsor_id int NOT NULL);
INSERT INTO members VALUES(1),(2);
INSERT INTO teams VALUES(1);
INSERT INTO clubs VALUES(10),(20),(30);
INSERT INTO sponsors VALUES(7,'Member',1,10),(8,'Team',1,20);`

// Each state records the two members' clubs, the team's club, surviving
// members and clubs, and the dependent destruction effect.
const sponsorStates = `[[10,null,20,2,3,[]],[30,null,20,2,3,[]],[30,null,20,2,3,[]],[null,null,20,1,3,[7]]]`

func TestRailsSponsor(t *testing.T) {
	_, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+sponsorSetup+`")
class Club < ActiveRecord::Base; end
class Removal < ActiveRecord::Base; end
class Sponsor < ActiveRecord::Base
 belongs_to :sponsorable, polymorphic: true
 belongs_to :club
 after_destroy { Removal.create!(sponsor_id: id) }
end
class Member < ActiveRecord::Base
 has_one :sponsor, as: :sponsorable, dependent: :destroy, autosave: true
 has_one :sponsor_club, through: :sponsor, source: :club
end
class Team < ActiveRecord::Base
 has_one :sponsor, as: :sponsorable
 has_one :sponsor_club, through: :sponsor, source: :club
end
def state
 members = Member.preload(:sponsor_club).index_by(&:id)
 [members[1]&.sponsor_club&.id, members[2]&.sponsor_club&.id, Team.first.sponsor_club.id,
  Member.count, Club.count, Removal.pluck(:sponsor_id)]
end
states = [state]
member = Member.first
member.sponsor.club = Club.find(30)
member.save!
states << state
Member.transaction do
 Member.first.destroy!
 raise ActiveRecord::Rollback
end
states << state
Member.first.destroy!
puts JSON.generate(states << state)
`)
	if string(out) != sponsorStates+"\n" {
		t.Fatal(string(out))
	}
}

func TestSponsor(t *testing.T) {
	ctx := t.Context()
	pool := testdb.Postgres(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, execErr := conn.Exec(ctx, sponsorSetup); execErr != nil {
		t.Fatal(execErr)
	}
	type club struct{ ID int32 }
	type member struct {
		clubs []club
		id    int32
	}
	type sponsor struct{ ID int32 }
	members := pgRelation[member]("", "members")
	type link struct {
		Kind   string `db:"sponsorable_type"`
		ID     int32
		ClubID int32 `db:"club_id"`
		Owner  int32 `db:"sponsorable_id"`
	}
	links := pgRelation[link]("", "sponsors")
	kind := arel.Column[*link, string]("sponsorable_type")
	store := pgStore[sponsor]("", "sponsors", []string{"sponsorable_type", "sponsorable_id"}, []string{"club_id"}, nil)
	base := record.NewAssociation("Member.SponsorClub", pgRelation[club]("", "clubs"), []string{"sponsorable_id"},
		func(m *member) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int4", m.id)} },
		func(m *member, c []club) { m.clubs = c })
	path := record.NewThrough(base, links, "s", []string{"id"}, []string{"club_id"}, []string{"id"}).WhereThrough(kind.Eq("Member"))
	var states [][]any
	state := func() {
		t.Helper()
		rows := []member{{id: 1}, {id: 2}}
		if preloadErr := record.Preload(ctx, pgdb.Wrap(conn), rows, path); preloadErr != nil {
			t.Fatal(preloadErr)
		}
		var ids [2]*int32
		for i, row := range rows {
			one, readErr := path.For(&row).Sole(ctx, pgdb.Wrap(conn))
			if len(row.clubs) == 0 && errors.Is(readErr, sql.ErrNoRows) {
				continue
			}
			if readErr != nil || len(row.clubs) != 1 || row.clubs[0] != *one {
				t.Fatal(row, one, readErr)
			}
			ids[i] = &one.ID
		}
		var team, count, clubs int32
		var removed []int32
		scanErr := conn.QueryRow(ctx, `SELECT club_id,(SELECT count(*) FROM members),(SELECT count(*) FROM clubs),
   ARRAY(SELECT sponsor_id FROM removals) FROM sponsors WHERE sponsorable_type='Team' AND sponsorable_id=1`).Scan(&team, &count, &clubs, &removed)
		if scanErr != nil {
			t.Fatal(scanErr)
		}
		states = append(states, []any{ids[0], ids[1], team, count, clubs, removed})
	}
	state()
	if row, updateErr := store.Update(ctx, pgdb.Wrap(conn), []any{"Member", int32(1)}, arel.Column[*sponsor, int32]("club_id").Set(30)); updateErr != nil || row.ID != 7 {
		t.Fatal(row, updateErr)
	}
	state()
	for _, rollback := range []bool{true, false} {
		cancel := errors.New("undo destruction")
		transactionFuncErr := nativeTransactionFunc(ctx, conn, func(tx pgx.Tx) error {
			row, destroyErr := store.Destroy(ctx, pgdb.Wrap(tx), "Member", int32(1))
			if destroyErr != nil {
				return destroyErr
			}
			if _, opErr := tx.Exec(ctx, "INSERT INTO removals(sponsor_id) VALUES ($1)", row.ID); opErr != nil {
				return opErr
			}
			if n, deleteAllErr := members.Where(arel.Column[*member, int32]("id").Eq(1)).DeleteAll(ctx, pgdb.Wrap(tx)); deleteAllErr != nil || n != 1 {
				t.Fatal(n, deleteAllErr)
			}
			if rollback {
				return cancel
			}
			return nil
		})
		if rollback && !errors.Is(transactionFuncErr, cancel) || !rollback && transactionFuncErr != nil {
			t.Fatal(transactionFuncErr)
		}
		state()
	}
	out, err := json.Marshal(states)
	if err != nil || string(out) != sponsorStates {
		t.Fatal(string(out), err)
	}
}
