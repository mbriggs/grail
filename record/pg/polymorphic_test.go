package pg_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

// The order mixes types sharing an ID, a repeated reference, dangling
// keys, empty types, an incomplete key and a valid zero ID.
const mixedSponsors = `
CREATE TEMP TABLE members(id int PRIMARY KEY, name text);
CREATE TEMP TABLE teams(id int PRIMARY KEY, title text);
CREATE TEMP TABLE sponsors(id int PRIMARY KEY, sponsorable_type text, sponsorable_id int);
INSERT INTO members VALUES (0,'Zero'),(1,'Ada');
INSERT INTO teams VALUES (1,'Blue'),(2,'Red');
INSERT INTO sponsors VALUES (1,'Team',1),(2,'Member',1),(3,'Team',1),
 (4,'Member',2),(5,'Team',2),(6,NULL,NULL),(7,'',NULL),(8,'Member',NULL),(9,'Member',0);`

const sponsorLabels = "Blue,Ada,Blue,-,Red,-,-,-,Zero"

func TestRailsMixedSponsors(t *testing.T) {
	_, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+mixedSponsors+`")
class Member < ActiveRecord::Base; end
class Team < ActiveRecord::Base; end
class Sponsor < ActiveRecord::Base
  belongs_to :sponsorable, polymorphic: true, optional: true
end
rows = Sponsor.order(:id).preload(:sponsorable).to_a
raise unless rows.reject { |s| s.association(:sponsorable).loaded? }.map(&:id) == [6, 7]
no_sql = ->(*args) { raise "unexpected query: #{args.last[:sql]}" }
ActiveSupport::Notifications.subscribed(no_sql, "sql.active_record") do
  raise unless rows[0].sponsorable.equal?(rows[2].sponsorable)
  print rows.map { |s|
    case target = s.sponsorable
    when Member then target.name
    when Team then target.title
    when nil then "-"
    end
  }.join(",")
end
`)
	if string(out) != sponsorLabels {
		t.Fatal(string(out))
	}
}

type sponsorMember struct {
	Name string
	ID   int32
}
type sponsorTeam struct {
	Title string
	ID    int32
}
type sponsorship struct {
	Kind   *string        `db:"sponsorable_type"`
	Target *int32         `db:"sponsorable_id"`
	Member *sponsorMember `db:"-"`
	Team   *sponsorTeam   `db:"-"`
	ID     int32
}

func sponsorKey(kind string) func(*sponsorship) []arel.Argument {
	return func(s *sponsorship) []arel.Argument {
		if s.Kind == nil || *s.Kind != kind || s.Target == nil {
			return nil
		}
		return []arel.Argument{arel.Arg("pg_catalog", "int4", *s.Target)}
	}
}

func setMember(s *sponsorship, items []sponsorMember) {
	s.Member = nil
	if len(items) > 0 {
		s.Member = &items[0]
	}
}

func setTeam(s *sponsorship, items []sponsorTeam) {
	s.Team = nil
	if len(items) > 0 {
		s.Team = &items[0]
	}
}

type sponsorPG struct {
	pgdb.DB
	binds []int
}

func (db *sponsorPG) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	db.binds = append(db.binds, len(args))
	return db.DB.Query(ctx, sql, args...)
}

type sponsorSQLite struct {
	*sql.DB
	binds []int
}

func (db *sponsorSQLite) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	db.binds = append(db.binds, len(args))
	return db.DB.QueryContext(ctx, query, args...)
}

func TestMixedSponsors(t *testing.T) {
	id := arel.Column[*sponsorship, int32]("id")
	keys := []string{"id"}
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		c, err := testdb.Postgres(t).Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Release()
		db := &sponsorPG{DB: c}
		if _, execErr := db.Exec(ctx, mixedSponsors); execErr != nil {
			t.Fatal(execErr)
		}
		members := record.NewAssociation("Member", pgRelation[sponsorMember]("", "members"), keys, sponsorKey("Member"), setMember)
		teams := record.NewAssociation("Team", pgRelation[sponsorTeam]("", "teams"), keys, sponsorKey("Team"), setTeam)
		rows, err := pgRelation[sponsorship]("", "sponsors").Order(id.Asc()).Preload(members, teams).All(ctx, pgdb.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		checkSponsors(t, rows, &db.binds, func() error { return record.Preload(ctx, pgdb.Wrap(db), rows, teams, members) })
	})
	t.Run("sqlite", func(t *testing.T) {
		ctx := t.Context()
		conn, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, conn)
		conn.SetMaxOpenConns(1)
		db := &sponsorSQLite{DB: conn}
		if _, execErr := db.ExecContext(ctx, mixedSponsors); execErr != nil {
			t.Fatal(execErr)
		}
		members := sqliteRelation("", "members", []string{"id", "name"}, func(m *sponsorMember) []any { return []any{&m.ID, &m.Name} })
		teams := sqliteRelation("", "teams", []string{"id", "title"}, func(m *sponsorTeam) []any { return []any{&m.ID, &m.Title} })
		sponsors := sqliteRelation("", "sponsors", []string{"id", "sponsorable_type", "sponsorable_id"}, func(s *sponsorship) []any { return []any{&s.ID, &s.Kind, &s.Target} })
		member := record.NewAssociation("Member", members, keys, sponsorKey("Member"), setMember)
		team := record.NewAssociation("Team", teams, keys, sponsorKey("Team"), setTeam)
		rows, err := sponsors.Order(id.Asc()).Preload(member, team).All(ctx, sqlite.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		checkSponsors(t, rows, &db.binds, func() error { return record.Preload(ctx, sqlite.Wrap(db), rows, team, member) })
	})
}

func checkSponsors(t *testing.T, rows []sponsorship, binds *[]int, reload func() error) {
	t.Helper()
	var labels []string
	for _, s := range rows {
		switch {
		case s.Member != nil && s.Team != nil:
			t.Fatal("ambiguous target", s)
		case s.Member != nil:
			labels = append(labels, s.Member.Name)
		case s.Team != nil:
			labels = append(labels, s.Team.Title)
		default:
			labels = append(labels, "-")
		}
	}
	if strings.Join(labels, ",") != sponsorLabels || rows[0].Team != rows[2].Team || !slices.Equal(*binds, []int{0, 3, 2}) {
		t.Fatal(labels, *binds)
	}
	// Change every team to a member and drop a member. The unloaded
	// branch must still clear its previous values without querying.
	for i := range rows {
		if rows[i].Team != nil {
			rows[i].Kind = rows[1].Kind
		}
	}
	rows[1].Target = nil
	*binds = nil
	if err := reload(); err != nil {
		t.Fatal(err)
	}
	if rows[0].Member == nil || rows[0].Member.Name != "Ada" || rows[0].Member != rows[2].Member || rows[1].Member != nil || !slices.Equal(*binds, []int{3}) {
		t.Fatal(rows, *binds)
	}
	for _, s := range rows {
		if s.Team != nil {
			t.Fatal("stale team", s)
		}
	}
}
