package recordgen_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func TestSourceArguments(t *testing.T) {
	for _, tc := range []struct {
		target    recordgen.Target
		pkg, want string
	}{
		{recordgen.SQLite, "_", "invalid package name"},
		{recordgen.PostgreSQL, "type", "invalid package name"},
		{recordgen.Target("unknown"), "models", "unknown generation target"},
	} {
		if src, err := tc.target.Generate(tc.pkg, nil, recordgen.Options{Associations: true}); len(src) != 0 || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q package %q: expected %s, got %v", tc.target, tc.pkg, tc.want, err)
		}
	}
}

func TestCollisions(t *testing.T) {
	c := schema.Column{Name: "user_id", TypeSchema: "pg_catalog", Type: "int8"}
	second := c
	second.Name = "user__id"
	_, err := recordgen.PostgreSQL.Generate("models", []schema.Table{{Name: "posts", Columns: []schema.Column{c, second}}}, recordgen.Options{Associations: true})
	if err == nil || !strings.Contains(err.Error(), "UserID") {
		t.Fatalf("ambiguous field names: %v", err)
	}
}

var (
	genModOnce sync.Once
	genModRoot string
	genModBody string
	genSumBody []byte
	genModErr  error
)

func runGeneratedTest(t *testing.T, moduleName, dir string, extraEnv ...string) {
	t.Helper()
	genModOnce.Do(func() {
		genModRoot, genModErr = filepath.Abs("..")
		if genModErr != nil {
			return
		}
		var modBytes []byte
		modBytes, genModErr = os.ReadFile("../go.mod")
		if genModErr != nil {
			return
		}
		genSumBody, genModErr = os.ReadFile("../go.sum")
		if genModErr != nil {
			return
		}
		genModBody = string(modBytes)
	})
	if genModErr != nil {
		t.Fatal(genModErr)
	}
	goMod := strings.Replace(genModBody, "module github.com/mbriggs/grail", "module "+moduleName, 1) +
		"\nrequire github.com/mbriggs/grail v0.0.0\nreplace github.com/mbriggs/grail => " + genModRoot + "\n"
	writeModelFile(t, dir, "go.mod", []byte(goMod))
	writeModelFile(t, dir, "go.sum", genSumBody)
	args := []string{"test", "-trimpath", "-count=1", "-shuffle=on"}
	if raceEnabled {
		args = append(args, "-race")
	}
	args = append(args, "-gcflags=-N -l -dwarf=false", "-ldflags=-s -w", ".")
	cmd := testcases.GoCommand(t.Context(), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), append([]string{"GOWORK=off"}, extraEnv...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func writeModelFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, root)
	if err := root.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func copyModelTests(t *testing.T, dir string, names ...string) {
	t.Helper()
	root, err := os.OpenRoot("testdata")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, root)
	for _, name := range names {
		src, readErr := root.ReadFile(name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		writeModelFile(t, dir, name, src)
	}
}

const scanTest = `package models
import (
 "context"
 "database/sql"
 "github.com/mbriggs/grail/record/pg"
 "testing"
 "os"
 "errors"
 "github.com/mbriggs/grail/arel"
 "github.com/mbriggs/grail/record"
 "github.com/jackc/pgx/v5"
)

type indexDB=record.DB
func relationOf[T any](s record.Collection[T])record.Relation[T]{return record.RelationOf(s)}

func taggedWith(tag State) arel.Predicate[*Product] {
 return Products.Tags.Contains(tag)
}

type queryCount int
func (n *queryCount) TraceQueryStart(ctx context.Context,_ *pgx.Conn,_ pgx.TraceQueryStartData)context.Context{*n++; return ctx}
func (*queryCount) TraceQueryEnd(context.Context,*pgx.Conn,pgx.TraceQueryEndData){}

func TestScan(t *testing.T) {
 ctx:=t.Context()
 config,err:=pgx.ParseConfig(os.Getenv("GRAIL_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 var queries queryCount
 config.Tracer=&queries
 conn,err:=pgx.ConnectConfig(ctx,config)
 if err!=nil{t.Fatal(err)}
 defer conn.Close(ctx)
 testExtensionDrift(t,conn)
 queries=0
 if err:=RegisterTypes(ctx,conn);err!=nil{t.Fatal(err)}
 if queries!=2{t.Fatalf("RegisterTypes ran %d statements, want one base lookup and one derived lookup",queries)}
 testNamedIndexes(t,pg.Wrap(conn))
 testNativeUpserts(t,conn)
 testXML(t,conn)
 testEnumDefaults(t,conn)
 testUUIDDefaults(t,conn)
 testFloatDefaults(t,conn)
 testDecimalDefaults(t,conn)
 testArrayDefaults(t,conn)
 testJSONDefaults(t,conn)
 zero,err:=ZeroInputs.Save(ctx,pg.Wrap(conn),ZeroInputs.New())
 if err!=nil || zero.Label!="" || zero.Address!="" || !zero.Computed {t.Fatal("typed NULL draft",zero,err)}
 testCitext(t,conn)
 testHstore(t,conn)
 testNetworks(t,conn)
 testBits(t,conn)
 testClockDefaults(t,conn)
 testIntervalDefaults(t,conn)
 testIntervalCalculations(t,conn)
 testLtree(t,conn)
 testProductDiff(t,conn)
 testComputedKey(t,conn)
 testComputedVectorRevision(t,conn)
 opts:=record.BatchOptions[Rank]{Size:1}
 seen:=0
 if err:=Ranks.FindEach(ctx,pg.Wrap(conn),opts,func(row *Rank)error{
   seen++
   if seen>3||row.Score.Int.Int64()!=int64(seen){t.Fatal("wrong cursor",seen,row)}
   row.Score.Int.SetInt64(99)
   return nil
 });err!=nil||seen!=3{t.Fatal(seen,err)}
 opts.Start=&Rank{}
 if err:=Ranks.FindEach(ctx,pg.Wrap(conn),opts,func(*Rank)error{return nil});err==nil{t.Fatal("accepted NULL bound")}
 opts.Start=nil
 opts.Order=[]arel.Order[*Rank]{Ranks.Label.Asc()}
 if err:=Ranks.FindEach(ctx,pg.Wrap(conn),opts,func(*Rank)error{return nil});err==nil{t.Fatal("accepted nondefault operator class")}
 for _,n:=range []string{"order","MixedCase"}{if _,ok:=conn.TypeMap().TypeForName(os.Getenv("TEST_NAMESPACE")+"."+n);!ok{t.Fatalf("unregistered %s",n)}}
 rows,err:=conn.Query(ctx,"SELECT * FROM "+pgx.Identifier{os.Getenv("TEST_NAMESPACE"),"products"}.Sanitize())
 if err!=nil{t.Fatal(err)}
 r,err:=pgx.CollectOneRow(rows,pgx.RowToStructByName[Product])
 if err!=nil{t.Fatal(err)}
 if r.ID!=1 || *r.State!=StateInProgress || (*r.Tags)[0]!=StateLive || r.History.Lower.Int32!=2 ||
    r.Cost.Int.Int64()!=300 || r.Doubled.Int.Int64()!=600 || r.Data!=nil || r.SKU!=nil || r.CreatedAt==nil {
    t.Fatalf("incorrect record: %+v",r)
 }
 raw,err:=conn.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 defer raw.Rollback(ctx)
 tx:=pg.Wrap(raw)
 created,err:=Products.Create(ctx,tx,Products.State.Set(StateLive))
 if err!=nil||created.ID==0||created.Doubled==nil||created.CreatedAt==nil{t.Fatalf("create: %+v %v",created,err)}
 if created.UpdatedAt.UTC().Year()!=2000{t.Error("overrode default",created.UpdatedAt)}
 if _,err:=tx.Exec(ctx,"ALTER TABLE "+pgx.Identifier{os.Getenv("TEST_NAMESPACE"),"products"}.Sanitize()+" ADD COLUMN deployed_later text");err!=nil{t.Fatal(err)}
 another,err:=Products.Create(ctx,tx,Products.State.Set(StateLive))
 if err!=nil{t.Fatal("warm insert after migration",err)}
 if _,err:=Products.Find(ctx,tx,another.ID);err!=nil{t.Fatal("find after migration",err)}
 if _,err:=Products.Destroy(ctx,tx,another.ID);err!=nil{t.Fatal("destroy after migration",err)}
 type report struct { Total int64; FirstID int64 }
 summary,err:=record.Scan[report](ctx,tx,arel.Query(Products).Project(arel.NumberOf(Products.Views).Sum().As("total"),arel.NumberOf(Products.ID).Min().As("first_id")).
 Where(Products.History.Contains(3),Products.Search.Search("english","sky"),Products.Data.IsNull()),func(r *report)[]any{return []any{&r.Total,&r.FirstID}})
 if err!=nil||len(summary)!=1||summary[0].Total!=4||summary[0].FirstID!=1{t.Fatalf("analytics: %+v %v",summary,err)}
 bumped,err:=Products.Update(ctx,tx,created.ID,arel.NumberOf(Products.Views).SetExpr(arel.NumberOf(Products.Views).Add(2)))
 if err!=nil||*bumped.Views!=6||bumped.UpdatedAt.UTC().Year()==2000{t.Fatalf("increment: %+v %v",bumped,err)}
 base:=ProductsAbove(-1).Where(Products.SKU.IsNull())
 nested:=MatchProductsByState(StateInProgress).As("inside").Where(Products.ID.In(1,3))
 tagged,err:=base.As("outside").Where(taggedWith(StateLive)).
 Where(Products.ID.InQuery(Products.ID.SelectFrom(nested)).Or(Products.State.Eq(StateLive))).
 Where(Products.ID.Between(1,created.ID),arel.NumberOf(Products.Cost).LtColumn(arel.NumberOf(Products.Doubled))).First(ctx,tx)
 if err!=nil||tagged.ID!=1{t.Fatalf("nested query: %+v %v",tagged,err)}
 joined,err:=base.Join(arel.On(arel.ColumnOf(Products.ID),record.RelationOf(PublishedProducts.Collection).As("visible"),arel.ColumnOf(PublishedProducts.ID))).All(ctx,tx)
 if err!=nil||len(joined)!=1||joined[0].ID!=created.ID{t.Fatalf("join: %+v %v",joined,err)}
 if n,err:=base.Where(Products.ID.In()).Count(ctx,tx);err!=nil||n!=0{t.Fatalf("empty membership: %d %v",n,err)}
 if ok,err:=base.Order(Products.ID.Desc()).Limit(1).Contains(ctx,tx,created);err!=nil||!ok{t.Fatal("function page",ok,err)}
 if ok,err:=nested.Contains(ctx,tx,created);err!=nil||ok{t.Fatal("filtered function",ok,err)}
 if err:=base.FindEach(ctx,tx,record.BatchOptions[Product]{},func(*Product)error{return nil});err==nil{t.Fatal("batched a function")}
 ranked,err:=base.InOrderOf(arel.Values(arel.ColumnOf(Products.State),StateLive,StateInProgress)).All(ctx,tx)
 if err!=nil||len(ranked)!=2||ranked[0].ID!=created.ID||ranked[1].ID!=1{t.Fatal(ranked,err)}
 live:=base.Where(Products.State.Eq(StateLive))
 if n,err:=live.Count(ctx,tx);err!=nil||n!=1{t.Fatalf("live: %d %v",n,err)}
 if n,err:=base.Count(ctx,tx);err!=nil||n!=2{t.Fatalf("branch: %d %v",n,err)}
 list,err:=base.Order(Products.ID.Desc()).Limit(1).All(ctx,tx)
 if err!=nil||len(list)!=1||list[0].ID!=created.ID{t.Fatalf("list: %+v %v",list,err)}
 item,err:=PublishedProducts.Where(PublishedProducts.ID.Eq(created.ID)).First(ctx,tx)
 if err!=nil||*item.ID!=created.ID{t.Fatalf("view: %+v %v",item,err)}
 if n,err:=ProductCounts.Count(ctx,tx);err!=nil||n!=1{t.Fatalf("materialized view: %v %v",n,err)}
 if n,err:=MatchProductsByState(StateLive).Count(ctx,tx);err!=nil||n!=1{t.Fatalf("overload: %v %v",n,err)}
 if n,err:=MatchProductsByInt8(created.ID).Count(ctx,tx);err!=nil||n!=1{t.Fatalf("id: %v %v",n,err)}
 if n,err:=AllProducts().Order(Products.ID.Asc()).Offset(1).Count(ctx,tx);err!=nil||n!=1{t.Fatalf("offset: %v %v",n,err)}
 // A SETOF products function carries the generated revision even after
 // an additive migration. A direct driver scan of the table does not.
 if _,ok:=Products.Original(r);ok{t.Fatal("tracked raw driver scan")}
 if _,err:=Products.Save(ctx,nil,r);err==nil{t.Fatal("saved raw driver scan")}
 edit:=list[0]
 if original,ok:=Products.Original(edit);!ok||original.ID!=created.ID||original.State==nil||*original.State!=StateLive{
   t.Fatal("missing function revision",original,ok)
 }else if _,tracked:=Products.Original(original);tracked{
   t.Fatal("original retained a revision chain")
 }
 edit.State=nil
 updated,err:=Products.Save(ctx,tx,edit)
 if err!=nil||updated.State!=nil{t.Fatalf("update: %+v %v",updated,err)}
 if _,err:=Products.Update(ctx,tx,created.ID,Products.Doubled.Null());err==nil{t.Fatal("generated column was writable")}
 if _,err:=Products.Destroy(ctx,tx,created.ID);err!=nil{t.Fatal(err)}
 if _,err:=Products.Find(ctx,tx,created.ID);!errors.Is(err,sql.ErrNoRows){t.Fatalf("missing: %v",err)}
 const org="org' OR true --"
 if _,err:=Memberships.Create(ctx,tx,Memberships.Org.Set(org),Memberships.Person.Set(4));err!=nil{t.Fatal(err)}
 if n,err:=Memberships.Where(Memberships.Org.ILike("ORG%").And(Memberships.Person.NotIn(1,2))).Count(ctx,tx);err!=nil||n!=1{t.Fatalf("text: %d %v",n,err)}
 m,err:=Memberships.Find(ctx,tx,org,4)
 if err!=nil||m.Org!=org||m.Person!=4{t.Fatalf("key: %+v %v",m,err)}
 if err:=raw.Rollback(ctx);err!=nil{t.Fatal(err)}
 if n,err:=Memberships.Count(ctx,pg.Wrap(conn));err!=nil||n!=0{t.Fatalf("escaped transaction: %d %v",n,err)}
}
`

// Type errors belong at the user's call site, before a database is reachable.
func TestQueryTypeErrors(t *testing.T) {
	t.Parallel()
	tables := []schema.Table{
		{Schema: "public", Name: "posts", Columns: []schema.Column{{Name: "author_id", TypeSchema: "pg_catalog", Type: "int8"}, {Name: "published", TypeSchema: "pg_catalog", Type: "bool"}, {Name: "payload", TypeSchema: "pg_catalog", Type: "xml"}}},
		{Schema: "public", Name: "users", Columns: []schema.Column{{Name: "id", TypeSchema: "pg_catalog", Type: "int8"}}},
	}
	tables[0].Columns = append(tables[0].Columns,
		schema.Column{Name: "path", TypeSchema: "Paths", Type: "ltree", TypeExtension: "ltree", DeclaredTypeSchema: "Paths", DeclaredType: "ltree"},
		schema.Column{Name: "host", TypeSchema: "pg_catalog", Type: "inet"},
		schema.Column{Name: "hardware", TypeSchema: "pg_catalog", Type: "macaddr"},
		schema.Column{Name: "duration", TypeSchema: "pg_catalog", Type: "interval"},
		schema.Column{Name: "period", TypeSchema: "pg_catalog", Type: "int4range"},
		schema.Column{Name: "periods", TypeSchema: "pg_catalog", Type: "int4multirange"})
	tables[0].ForeignKeys = []schema.ForeignKey{{Name: "author_fk", Columns: []string{"author_id"}, ReferencedSchema: "public", ReferencedTable: "users", ReferencedColumns: []string{"id"}}}
	for _, associations := range []bool{false, true} {
		data, err := recordgen.PostgreSQL.Generate("models", tables, recordgen.Options{Associations: associations})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "pgtype.LtreeCodec{}") || strings.Contains(string(data), "conn.LoadTypes(") {
			t.Fatal("a scalar extension needs only its base codec lookup")
		}
		rejectInvalidCalls(t, data)
	}
}

func rejectInvalidCalls(t *testing.T, data []byte) {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "records.gen.go")
	calls := filepath.Join(dir, "calls.go")
	writeModelFile(t, dir, "records.gen.go", data)
	const invalid = `package models
import ("github.com/mbriggs/grail/arel"; "github.com/mbriggs/grail/record"; "github.com/mbriggs/grail/model")
var _ model.TypedField[Post, bool] = Posts.AuthorID
var _ model.TypedField[Post, int64] = Users.ID
var _ record.Assignment[Post] = Users.ID.Set(1)
var _ = Posts.Published.Set("false")
var _ = Posts.Duration.Mul(Post{}.Duration)
var _ = Posts.Duration.Div(Post{}.Duration)
var _ = arel.Average(Users, Posts.Duration)
var _ = arel.Sum(Posts, Posts.Published)
var _ = Posts.Path.Like("Top%")
var _ = Posts.Path.ILike("Top%")
var _ = Posts.Hardware.Eq("01:23:45:67:89:0a")
var _ = Posts.Host.Set(Post{}.Hardware)
var _ = Posts.AuthorID.SetPtr(new(bool))
var _ = Posts.Where(Posts.AuthorID.Eq("wrong"))
var _ = Posts.Where(Users.ID.Eq(1))
var _ = Posts.Where(Posts.Published.Gt(true))
var _ = Posts.Periods.Contains(int64(1))
var _ = Posts.Periods.Overlaps(Post{}.Period)
var _ = Posts.Period.ContainsRange(Post{}.Periods)
var _ = Posts.Periods.Upper().Eq(false)
var _ = Posts.Payload.Lower()
var _ = Posts.Payload.ILike("%foo%")
var _ = Posts.Payload.Lt("<foo/>")
var _ = Posts.Where(Posts.Published.InQuery(Users.ID.SelectFrom(Users)))
var _ = Posts.Join(arel.On(Posts.Published, Users, Users.ID))
var _ = arel.Query(Posts).Project(Users.ID)
var _ = arel.ColumnOf(Posts.Published).SetExpr(arel.NumberOf(Posts.AuthorID).Add(1))
var _ = arel.Query(Posts).GroupBy(Users.ID)
var _ = arel.Update[*Post]("public","posts").Set(Users.ID.Set(1))
var _ = record.RelationOf(Users.Collection).Preload(Posts.Author)
var _ = record.Recount(Posts.AuthorID, Users.Posts)
var _ = record.Add(Posts.Published,true)
var _ = record.Add(Posts.AuthorID,"one")
var _ record.CounterUpdate[Post] = record.Add(Users.ID,1)
var _ = arel.Into(arel.ColumnOf(Posts.AuthorID), func(*Post) *bool { return nil })
var _ = arel.SelectInto(Posts, arel.Into(arel.ColumnOf(Users.ID), func(*User) *int64 { return nil }))
var _ = Posts.AuthorID.InQuery(arel.SelectInto(Users, arel.Into(arel.ColumnOf(Users.ID), func(*User) *int64 { return nil })))
var _, _ = record.RelationOf(Posts.Collection).Contains(nil, nil, User{})
var _, _ = record.RelationOf(Posts.Collection).FindMany(nil, nil, record.Key[User]{})
var _ = record.RelationOf(Posts.Collection).InOrderOf(arel.Values(arel.ColumnOf(Users.ID), 1))
var _ = record.RelationOf(Posts.Collection).InOrderOf(arel.Values(arel.ColumnOf(Posts.AuthorID), "x"))
var _ = record.RelationOf(Posts.Collection).InOrderOf(arel.Values(arel.ColumnOf(Posts.Published)).ThenGroup(42))
var _ = record.RelationOf(Posts.Collection).Excluding(User{})
var _ = record.RelationOf(Posts.Collection).ExcludingQuery(Users)
var _ = Users.Posts.Excluding(User{})
`
	writeModelFile(t, dir, "calls.go", []byte(invalid))
	out, err := testcases.GoCommand(t.Context(), "test", "-gcflags=-e", source, calls).CombinedOutput()
	if err == nil {
		t.Fatal("invalid queries compiled")
	}
	if strings.Contains(string(out), "records.gen.go:") {
		t.Fatalf("generator introduced errors:\n%s", out)
	}
	for i, call := range strings.Split(invalid, "\n") {
		if !strings.HasPrefix(call, "var ") {
			continue
		}
		line := fmt.Sprintf("calls.go:%d:", i+1)
		if !strings.Contains(string(out), line) {
			t.Fatalf("missing diagnostic for %s\n%s", line, out)
		}
	}
}

func TestCounterEligibility(t *testing.T) {
	for _, target := range []recordgen.Target{recordgen.PostgreSQL, recordgen.SQLite} {
		number := func(name string) schema.Column {
			if target == recordgen.SQLite {
				return schema.Column{Name: name, Type: "INTEGER"}
			}
			return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
		}
		table := schema.Table{Name: "roles", PrimaryKey: []string{"id"}, Columns: []schema.Column{number("id"), number("tenant"), number("member"), number("lock_version")}, ForeignKeys: []schema.ForeignKey{{Columns: []string{"tenant", "member"}, ReferencedTable: "members"}}}
		source, err := target.Generate("models", []schema.Table{table}, recordgen.Options{Associations: true})
		if err != nil || strings.Contains(string(source), "func (opsRole) UpdateCounters") {
			t.Fatal("unexpected counters", target, err)
		}
		table.Columns = append(table.Columns, number("votes"))
		source, err = target.Generate("models", []schema.Table{table}, recordgen.Options{Associations: true})
		if err != nil || !strings.Contains(string(source), "func (opsRole) UpdateCounters(") || !strings.Contains(string(source), "func (opsRole) UpdateCountersWhere(") {
			t.Fatal("missing counter operations", target, err)
		}
	}
}

func TestLockVersionDiagnostic(t *testing.T) {
	for _, target := range []recordgen.Target{recordgen.PostgreSQL, recordgen.SQLite} {
		for _, tc := range []struct {
			name   string
			change func(*schema.Table, *schema.Column)
			reason string
			locked bool
		}{
			{"ordinary", nil, "", true},
			{"absent", func(_ *schema.Table, c *schema.Column) { c.Name = "revision_number" }, "", false},
			{"nullable", func(_ *schema.Table, c *schema.Column) { c.Nullable = true; c.Default = "0" }, "NOT NULL", false},
			{"generated", func(_ *schema.Table, c *schema.Column) { c.Generated = "stored" }, "generated", false},
			{"identity", func(_ *schema.Table, c *schema.Column) { c.Identity = "by default" }, "generated", false},
			{"key", func(t *schema.Table, _ *schema.Column) { t.PrimaryKey = []string{"id", "lock_version"} }, "primary key", false},
			{"unkeyed", func(t *schema.Table, _ *schema.Column) { t.PrimaryKey = nil }, "primary key", false},
			{"view", func(t *schema.Table, _ *schema.Column) { t.Kind = "view"; t.PrimaryKey = nil }, "", false},
			{"text", func(_ *schema.Table, c *schema.Column) {
				c.Type = "text"
				if target == recordgen.SQLite {
					c.Type = "TEXT"
				}
			}, "integer", false},
		} {
			t.Run(string(target)+"/"+tc.name, func(t *testing.T) {
				id := schema.Column{Name: "id", Type: "int8", TypeSchema: "pg_catalog"}
				if target == recordgen.SQLite {
					id.Type = "INTEGER"
					id.TypeSchema = ""
				}
				table := schema.Table{Engine: schema.Engine(target), Name: "items", PrimaryKey: []string{"id"}, Columns: []schema.Column{id, id}}
				col := &table.Columns[1]
				col.Name = "lock_version"
				if tc.change != nil {
					tc.change(&table, col)
				}
				err := recordgen.CheckLockVersion(table)
				if (err != nil) != (tc.reason != "") || err != nil && (!strings.Contains(err.Error(), "items.lock_version") || !strings.Contains(err.Error(), tc.reason)) {
					t.Fatalf("diagnostic %v, want %q", err, tc.reason)
				}
				src, err := target.Generate("models", []schema.Table{table}, recordgen.Options{Associations: true})
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(src), "Versioned: true") != tc.locked || strings.Contains(string(src), "expectedVersion ") != tc.locked {
					t.Fatalf("expected locked=%v", tc.locked)
				}
			})
		}
	}
}
