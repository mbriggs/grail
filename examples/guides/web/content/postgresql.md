# Use more of PostgreSQL

Search texts, keep lists and JSON, and read from a second database.

Everything in the other guides works the same on PostgreSQL and SQLite. This page is about what only PostgreSQL has. An application made with `grail new` uses it unless you add `--sqlite`.

The examples are a list of talks.

```sql
CREATE TABLE talks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title text NOT NULL,
    body text NOT NULL,
    tags text[] NOT NULL DEFAULT '{}',
    settings jsonb NOT NULL DEFAULT '{}'
);
```

Write such columns into a [migration](/guides/database) yourself. `grail generate` knows the common types only. After `db:migrate`, the Go code for the table has methods that fit each column.

## Search in texts {#words}

`ContainsFold` finds letters anywhere in a text. PostgreSQL’s search finds words. It knows that “flying” and “flies” belong together, and that “the” doesn’t matter.

Let PostgreSQL keep the words of a talk in a column of its own, with an index. Here the title counts for more than the text.

```sql
ALTER TABLE talks ADD COLUMN search tsvector NOT NULL GENERATED ALWAYS AS (
    setweight(to_tsvector('english', title), 'A') || to_tsvector('english', body)
) STORED;
CREATE INDEX talks_on_search ON talks USING gin (search);
```

The column fills itself whenever a talk changes. Name the same language when you search.

```go
talks, err := Talks.Where(Talks.Search.Search("english", "heron -zoo")).Limit(20).All(ctx, db)
```

You can pass on what somebody typed. Words in quotes have to follow each other, `or` allows either one, and a minus leaves a word out. Nothing they type is an error.

To show the best matches first, [write the query in SQL](/guides/find-records#sql), in `domain/queries.sql`.

```sql
-- name: RankTalks :many
-- params: words string
-- result: id int64, title string
SELECT id, title
FROM talks
WHERE search @@ websearch_to_tsquery('english', $1)
ORDER BY ts_rank(search, websearch_to_tsquery('english', $1)) DESC, id
LIMIT 20;
```

For one column without weights you don’t need the extra column. Index `to_tsvector('english', title)` with `gin`, and search with `Talks.Title.Search("english", words)`.

The search doesn’t forgive typing mistakes. For that, look at PostgreSQL’s [pg_trgm](https://www.postgresql.org/docs/current/pgtrgm.html) extension.

## Keep a list in a column {#lists}

`tags` is a list of words, and a `[]string` in Go.

```go
both := Talks.Where(Talks.Tags.ContainsAll([]string{"birds", "water"}))
either := Talks.Where(Talks.Tags.Overlaps([]string{"birds", "water"}))
```

An index makes both fast: `CREATE INDEX talks_on_tags ON talks USING gin (tags);`. `Talks.Tags.Contains("birds")` asks for one word, but doesn’t use that index.

A list is right for plain words that belong to the row. If a tag has a color or a page of its own, or you want to rename it everywhere, make it [a table](/guides/database#references).

## Keep JSON {#json}

Use `jsonb` for data whose shape isn’t yours, such as what another service sent, or settings that differ from row to row.

```go
type TalkSettings struct {
	Recorded bool   `json:"recorded"`
	Language string `json:"language"`
}

func SetTalkSettings(ctx context.Context, db record.DB, id int64, settings TalkSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = Talks.Update(ctx, db, id, Talks.Settings.Set(data))
	return err
}
```

Reading works the other way, with `json.Unmarshal(talk.Settings, &settings)`. Import `encoding/json/v2`.

```go
recorded := Talks.Where(Talks.Settings.Contains(jsontext.Value(`{"recorded": true}`)))
french := Talks.Where(Talks.Settings.TextAt("language").Eq("fr"))
```

A `gin` index on the column serves `Contains`. For a value you ask for often, such as the language, a column of its own is simpler. The database can then check it, and your editor knows its name.

## Refuse two bookings at once {#ranges}

PostgreSQL can store a stretch of time and refuse two that overlap. No check in Go can do that safely, since two people can book in the same moment.

```sql
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE TABLE bookings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    room text NOT NULL,
    during tstzrange NOT NULL,
    CONSTRAINT bookings_one_at_a_time EXCLUDE USING gist (room WITH =, during WITH &&)
);
```

The one who comes second gets an error from the constraint. Look for its name and say something useful.

```go
var ErrRoomTaken = errors.New("the room is taken at that time")

func BookRoom(ctx context.Context, db record.DB, room string, from, until time.Time) (Booking, error) {
	during := pgtype.Range[pgtype.Timestamptz]{
		Lower: pgtype.Timestamptz{Time: from, Valid: true}, LowerType: pgtype.Inclusive,
		Upper: pgtype.Timestamptz{Time: until, Valid: true}, UpperType: pgtype.Exclusive,
		Valid: true,
	}
	booking, err := Bookings.Create(ctx, db, Bookings.Room.Set(room), Bookings.During.Set(during))
	if failed, ok := errors.AsType[*pgconn.PgError](err); ok && failed.ConstraintName == "bookings_one_at_a_time" {
		return Booking{}, ErrRoomTaken
	}
	return booking, err
}
```

One booking can start at the moment another ends, because the end isn’t part of it.

An extension such as `btree_gist` comes with PostgreSQL, but each database has to turn it on. Your database user may need the right to do so. Some hosts only allow a list of them.

## Read from a second database {#replica}

A replica is a copy that follows your main database. Long reports can run there, out of everybody’s way. Open it next to the main pool, in `internal/boot`.

```go
// Replica is for reports. Nothing can be written through it.
func Replica(ctx context.Context) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(os.Getenv("REPLICA_URL"))
	if err != nil {
		return nil, errors.New("invalid REPLICA_URL")
	}
	config.ConnConfig.RuntimeParams["timezone"] = "UTC"
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	return pgxpool.NewWithConfig(ctx, config)
}
```

Every function takes the database it should use, so you choose by what you pass. Hand `boot.Wrap(replica)` to your controllers in a field of its own, such as `Reports`.

```go
busiest, err := domain.RankTalks(ctx, c.Reports, "herons")
```

A replica is always a little behind, usually by less than a second, and sometimes by minutes.

| You want to | Read from |
| --- | --- |
| Count last month’s visitors | The replica |
| Show what somebody just saved | The main database |
| Decide whether a change is allowed | The main database, in the same transaction |

Don’t wait two seconds and hope. And start without one, since most slow reports only need an [index](/guides/find-records#sql).

## Use somebody else’s tables {#other}

Migrations and generated code belong to one database, the one in `DATABASE_URL`. For a few reads from another, open a pool as above and write SQL.

```go
var visitors int64
err := pool.QueryRow(ctx, "SELECT count(*) FROM visits WHERE day = $1", day).Scan(&visitors)
```

Two databases can’t share a transaction. If one change belongs in both, save it in yours along with a [job](/guides/jobs) that carries it over.
