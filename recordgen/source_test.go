package recordgen_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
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

// Compile the actual generated source in a separate Go invocation. The second
// connection has no type registrations left over from the catalog reader.
func TestRecordScan(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	ctx := t.Context()
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	const ns = "records"
	_, err = conn.Exec(ctx, "CREATE SCHEMA "+ns+"; SET search_path="+ns+`;
 CREATE TYPE "order" AS ENUM ('first'); CREATE TYPE "MixedCase" AS ENUM ('hello','O''Connor');
 CREATE SCHEMA "NativeText";
 CREATE EXTENSION citext WITH SCHEMA "NativeText";
 CREATE EXTENSION hstore WITH SCHEMA "NativeText";
 CREATE SCHEMA "Paths";
 CREATE EXTENSION ltree WITH SCHEMA "Paths";
 CREATE DOMAIN topic_path AS "Paths".ltree;
 CREATE TABLE topics(id bigserial PRIMARY KEY, path "Paths".ltree NOT NULL DEFAULT 'Top',
   previous topic_path, aliases "Paths".ltree[] NOT NULL DEFAULT '{"Top.One","Top.Two"}');
 CREATE FUNCTION subtree(root "Paths".ltree) RETURNS SETOF topics LANGUAGE SQL STABLE AS
 $$ SELECT * FROM records.topics WHERE path OPERATOR("Paths".<@) root $$;
 CREATE FUNCTION matching_topics(pattern text) RETURNS SETOF topics LANGUAGE SQL STABLE AS
 $$ SELECT * FROM records.topics WHERE path OPERATOR("Paths".~) pattern::"Paths".lquery $$;
 CREATE DOMAIN attributes AS "NativeText".hstore;
 CREATE TABLE profiles(id bigserial PRIMARY KEY, settings "NativeText".hstore NOT NULL DEFAULT '"language"=>"en", "tz"=>NULL',
   tags attributes, payload "NativeText".hstore[] DEFAULT ARRAY['"key"=>"NULL"'::"NativeText".hstore]);
 CREATE DOMAIN nickname AS "NativeText".citext DEFAULT 'anonymous';
 CREATE TABLE zero_inputs(id bigserial PRIMARY KEY,
   label nickname NOT NULL DEFAULT NULL::"NativeText".citext,
   address "NativeText".citext NOT NULL DEFAULT NULL::text,
   computed boolean NOT NULL DEFAULT (NULL::text IS NULL));
 CREATE DOMAIN email AS "NativeText".citext CONSTRAINT email_format CHECK (position('@' in VALUE::text)>1);
 CREATE TYPE records.int4 AS ENUM ('draft','active');
 CREATE TABLE subscribers(id bigserial PRIMARY KEY, address email NOT NULL, aliases "NativeText".citext[] NOT NULL DEFAULT '{"AdA","RoSe"}',
   lock_version records.int4 NOT NULL DEFAULT 'draft');
 CREATE TYPE state AS ENUM ('in progress','live');
 CREATE DOMAIN price AS numeric(10,2) DEFAULT 0 NOT NULL;
 CREATE DOMAIN discount AS price DEFAULT 2.785;
 CREATE DOMAIN retail AS discount;
 CREATE DOMAIN publication AS state DEFAULT 'live';
 CREATE DOMAIN cutoff AS timestamp(2) DEFAULT '2024-01-01 12:34:56.789';
 CREATE TABLE products(id bigserial PRIMARY KEY, cost price, sale retail, rebate price DEFAULT -12.345,
 deadline cutoff, visibility publication, state state DEFAULT 'in progress', tags state[],
 score integer[] NOT NULL DEFAULT '{4,4,2}', names varchar[] DEFAULT '{foo,bar,"x,y",it''s,"","NULL","a\\b"}',
 rankings integer[] DEFAULT ARRAY[4,4,2], labels text[] DEFAULT ARRAY['foo','bar','x,y','O''Connor'],
 short_label varchar(2) DEFAULT 'xy ', short_labels varchar(2)[] DEFAULT ARRAY['ßé   ', 'Z'],
 short_codes varchar(2)[] DEFAULT '{"ab   ","a "}',
 badge char(4) NOT NULL DEFAULT 'é', code bpchar DEFAULT 'O''Connor',
 zones char(2)[] DEFAULT '{"a","ßé  "}', marks char(3)[] DEFAULT ARRAY['Z','雪'], banner char(80) DEFAULT '雪',
 choices boolean[] DEFAULT ARRAY[true,false], costs numeric(6,2)[] DEFAULT ARRAY[2.785::numeric(6,2),12.345::numeric(6,2)],
 schedules timestamptz[] DEFAULT ARRAY[now()],
 snippets text[] DEFAULT '{}', decimals numeric(10,2)[] DEFAULT '{}', rates numeric(6,2)[] DEFAULT '{2.785,-12.345}',
 chunks bytea[] DEFAULT '{"\\x00ff","\\x"}',
 phases state[] DEFAULT '{live,"in progress"}',
 ratio numeric DEFAULT 3.14159265358979323846, fee numeric(5,2) DEFAULT -12.345,
 pack_size numeric(4,-1) DEFAULT 145, amount numeric(10,2) NOT NULL DEFAULT 2.78,
 adjustment_units smallint DEFAULT -0.5, whole_units integer NOT NULL DEFAULT 2.5,
 bulk_units bigint DEFAULT 9007199254740992.5,
 permissions json DEFAULT '  {"users":"read","posts":["read","write"]}  ',
 with_defaults jsonb DEFAULT '{"list":[]}', payload json NOT NULL DEFAULT '{}',
 optional jsonb DEFAULT 'null', required json NOT NULL DEFAULT 'null',
 objects json[] DEFAULT '{"{\"key\":\"O''Connor\"}","null"}',
 doc json, markup xml, location point, outline polygon, stops point[], samples json[],
 route path, bounds box, disk circle, segment lseg, axis line, routes path[],
 positive double precision DEFAULT 'Infinity', missing real NOT NULL DEFAULT 'NaN',
 samples_float real[] DEFAULT '{NaN,Infinity,-Infinity,1.23456789}', negative_zero double precision DEFAULT '-0',
 days date[] DEFAULT '{2024-02-29,2000-01-01}',
 starts timestamp(3)[] DEFAULT '{"1999-12-31 23:59:59.9995","2000-01-01 00:00:00.0005"}',
 moments timestamptz[] DEFAULT '{"2025-11-02 01:30:00.000123-04","2025-11-02 01:30:00.000123-05"}',
 quality real, measurements double precision[], observed_at timestamptz[],
 before_epoch timestamp(3) DEFAULT '1999-12-31 23:59:59.999500',
 after_epoch timestamp(3) DEFAULT '2000-01-01 00:00:00.000500',
 history int4range, data jsonb, sku uuid, search tsvector, views int DEFAULT 4, priority "order" DEFAULT 'first', greeting "MixedCase" DEFAULT 'O''Connor', updated_at timestamptz NOT NULL DEFAULT '2000-01-01 UTC', created_at timestamptz DEFAULT now(),
 doubled numeric GENERATED ALWAYS AS (cost * 2) STORED);
 CREATE TABLE preferences(id bigint PRIMARY KEY NOT NULL, label text NOT NULL DEFAULT 'O''Connor',
  literal bytea NOT NULL DEFAULT 'varbinary_default', looks_hex bytea NOT NULL DEFAULT '0xDEADBEEF',
  empty_bytes bytea DEFAULT '\x', arbitrary bytea DEFAULT '\x00275cff',
  rate double precision NOT NULL DEFAULT 2.78, adjustment double precision DEFAULT -1.25e-6,
  precise double precision DEFAULT '1.0000000000000002', single_value real DEFAULT 1.23456789,
  note text DEFAULT 'first
second', enabled boolean NOT NULL DEFAULT true,
  delta bigint NOT NULL DEFAULT -5, amount bigint DEFAULT 7, computed bigint NOT NULL DEFAULT (abs(-9)));
 CREATE TABLE restock_rules(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, units bigint DEFAULT (abs(-7)),
   enabled boolean NOT NULL DEFAULT TRUE, lock_version bigint NOT NULL DEFAULT 0);
 CREATE TABLE tallies(tenant TEXT NOT NULL, slot bigint NOT NULL, likes bigint, replies bigint, lock_version bigint NOT NULL DEFAULT 0, counted_at timestamptz, PRIMARY KEY(tenant,slot));
 INSERT INTO tallies(tenant,slot) VALUES('a',1),('a',2),('b',1);
 CREATE TABLE tally_events(id bigint PRIMARY KEY NOT NULL, tenant TEXT, slot bigint, kind TEXT NOT NULL, parent_id bigint REFERENCES tally_events(id), children bigint, FOREIGN KEY(tenant,slot) REFERENCES tallies(tenant,slot));
 INSERT INTO tally_events(id,tenant,slot,kind,parent_id) VALUES(1,'a',1,'post',NULL),(2,'a',1,'reply',1),(3,'a',1,'reply',1),(4,'b',1,'reply',NULL),(5,NULL,1,'reply',NULL);
 CREATE TABLE visits(id bigint NOT NULL PRIMARY KEY, name TEXT NOT NULL, created_on DATE NOT NULL, updated_on DATE NOT NULL DEFAULT '2001-01-01', updated_at timestamptz NOT NULL, seen_at timestamptz, lock_version bigint NOT NULL DEFAULT 0);
 CREATE TABLE slugs(code text NOT NULL, digest bytea GENERATED ALWAYS AS (decode(code,'hex')) STORED PRIMARY KEY);
 CREATE TABLE titles(id bigserial PRIMARY KEY, tenant bigint NOT NULL DEFAULT NULL::integer, title text NOT NULL, state text NOT NULL, note varchar(100) NOT NULL DEFAULT NULL,
   folded text GENERATED ALWAYS AS (lower(title)) STORED NOT NULL,
   search_document tsvector GENERATED ALWAYS AS (to_tsvector('simple',title)) STORED,
   published_on DATE DEFAULT '2024-02-29', review_at timestamptz DEFAULT '2001-01-01 00:00:01.123456+05:45',
   computed_at timestamptz DEFAULT CURRENT_TIMESTAMP, created_at timestamptz DEFAULT NULL::timestamptz(3), updated_on date DEFAULT NULL, updated_at timestamptz NOT NULL DEFAULT '2000-01-01 00:00:00+00:00', CONSTRAINT catalog_deferred UNIQUE(note) DEFERRABLE);
 CREATE UNIQUE INDEX "catalog (folded)" ON titles(tenant,lower(title) COLLATE "C" text_pattern_ops DESC NULLS LAST) INCLUDE(note) WHERE state='live' AND title <> 'x,) --';
 CREATE INDEX catalog_nonunique ON titles(title);
 CREATE TABLE tokens(id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  reference uuid DEFAULT 'A0EEBC999C0B4EF8BB6D6BB9BD380A11',
  owner uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
  related uuid[] DEFAULT '{A0EEBC999C0B4EF8BB6D6BB9BD380A11}', others uuid[] DEFAULT '{}');
 CREATE DOMAIN warranty AS interval(3) DEFAULT 'P1Y2M3DT4H5M6.234567S';
 CREATE TABLE subscriptions(id bigserial PRIMARY KEY,
   default_term interval DEFAULT 'P3Y', minimum_term warranty NOT NULL,
   maximum_term interval NOT NULL DEFAULT 'P6Y5M4DT3H2M1S',
   all_terms interval[] NOT NULL DEFAULT ARRAY[interval '1 month',interval '1 year',interval '1 hour'],
   reminders interval(3)[] NOT NULL DEFAULT '{"1 year -2 days +03:00:00.1235","-00:00:00.0005","24:00:00"}',
   spans interval year[] NOT NULL DEFAULT '{"-15 months","3 months","2 days"}',
   grace interval(0) DEFAULT interval '1000000000 hours 0.5 seconds', elapsed interval DEFAULT '0',
   computed interval DEFAULT make_interval(days=>3));
 CREATE DOMAIN opening_hour AS time(2) DEFAULT '13:30:59.995';
 CREATE TABLE shifts(id bigserial PRIMARY KEY, opens opening_hour NOT NULL,
   closes time(3) NOT NULL DEFAULT '23:59:59.9995', midnight time NOT NULL DEFAULT '00:00',
   final_hour time DEFAULT '24:00', sample time(6) DEFAULT '02:01:00.456'::time(2),
   breaks time(1)[] NOT NULL DEFAULT '{"00:00:00","24:00:00","13:01:01.05"}',
   periods time[] DEFAULT ARRAY[time '22:10', time '01:20:00.000001'],
   computed time DEFAULT LOCALTIME, stamp timestamp(1) DEFAULT '1999-12-31 23:59:59.9501'::timestamp(2));
 CREATE DOMAIN mask AS bit(3) DEFAULT B'101';
 CREATE TABLE switches(id bigserial PRIMARY KEY, flags bit(8) NOT NULL DEFAULT '00000011',
  extra bit varying(4) DEFAULT '0011', empty_bits varbit NOT NULL DEFAULT B'', missing bit,
  status mask NOT NULL, codes bit(2)[] NOT NULL DEFAULT '{11,00}',
  variants varbit(9)[] NOT NULL DEFAULT ARRAY[B'101', B'0010'], octet bit(8) DEFAULT X'0A');
 CREATE TABLE workstations(id bigserial PRIMARY KEY, host inet DEFAULT '192.168.1.1', network cidr DEFAULT '192.168.1.0/24',
  hardware macaddr DEFAULT 'ff:ff:ff:ff:ff:ff', peer macaddr8 NOT NULL DEFAULT '00:01:02:03:04:05',
  cards macaddr[] NOT NULL DEFAULT '{"01:23:45:67:89:0a"}', peers macaddr8[] NOT NULL DEFAULT '{"00:11:22:33:44:55:66:77"}',
  hosts inet[] NOT NULL DEFAULT '{"2001:db8::1234/64","::ffff:192.0.2.1"}', subnets cidr[] NOT NULL DEFAULT '{"2001:db8::/32","0.0.0.0/0"}');
 CREATE TABLE ranks(score numeric PRIMARY KEY, label text NOT NULL);
 CREATE UNIQUE INDEX rank_label_pattern ON ranks(label text_pattern_ops);
 INSERT INTO ranks VALUES (3,'c'),(1,'a'),(2,'b');
 CREATE VIEW published_products AS SELECT id,cost FROM products WHERE state='live';
 CREATE MATERIALIZED VIEW product_counts AS SELECT count(*) AS total FROM products;
 CREATE FUNCTION products_above(minimum integer) RETURNS SETOF products LANGUAGE SQL STABLE SET search_path FROM CURRENT AS
 $$ SELECT * FROM products WHERE cost>minimum $$;
 CREATE FUNCTION all_products() RETURNS SETOF products LANGUAGE SQL STABLE SET search_path FROM CURRENT AS $$ SELECT * FROM products $$;
 CREATE FUNCTION match_products(id bigint) RETURNS SETOF products LANGUAGE SQL STABLE SET search_path FROM CURRENT AS $$ SELECT * FROM products WHERE products.id=$1 $$;
 CREATE FUNCTION match_products(status state) RETURNS SETOF products LANGUAGE SQL STABLE SET search_path FROM CURRENT AS $$ SELECT * FROM products WHERE products.state=$1 $$;
 CREATE TABLE memberships(person int,org text,description text,PRIMARY KEY(org,person));
 INSERT INTO products(cost,state,tags,history,search) VALUES (3,'in progress',array['live'::state],'[2,4)',to_tsvector('english','Blue skies'))`)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := conn.Exec(ctx, `SET extra_float_digits = -5;
 SET bytea_output = 'escape';
 SET standard_conforming_strings = off;
 SET DateStyle = 'German, DMY';
 SET IntervalStyle = 'iso_8601';
 SET TIME ZONE 'Asia/Kathmandu'`); execErr != nil {
		t.Fatal(execErr)
	}
	tables, err := schema.Inspect(ctx, conn.Conn(), ns)
	if err != nil {
		t.Fatal(err)
	}
	var restored bool
	if scanErr := conn.QueryRow(ctx, `SELECT current_setting('extra_float_digits')='-5'
 AND current_setting('bytea_output')='escape'
 AND current_setting('standard_conforming_strings')='off'
 AND current_setting('DateStyle')='German, DMY'
 AND current_setting('IntervalStyle')='iso_8601'
 AND current_setting('TimeZone')='Asia/Kathmandu'`).Scan(&restored); scanErr != nil || !restored {
		t.Fatal("inspection changed session settings", scanErr)
	}
	if len(tables) != 21 || tables[3].Name != "products" || tables[3].Columns[0].Sequence == "" {
		t.Fatalf("serial sequence missing: %+v", tables)
	}
	if _, sourceErr := recordgen.SQLite.Generate("models", tables, recordgen.Options{Associations: true}); sourceErr == nil {
		t.Fatal("accepted PostgreSQL catalog as SQLite")
	}
	data, err := recordgen.PostgreSQL.Generate("models", tables, recordgen.Options{Through: []recordgen.Through{{Owner: "tallies", Via: "TallyEvents", Source: "Parent"}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeModelFile(t, dir, "records.gen.go", data)
	writeModelFile(t, dir, "records_test.go", []byte(scanTest))
	copyModelTests(t, dir, "index_test.go", "rules_test.go", "native_upsert_test.go")
	runGeneratedTest(t, "grail.test/recordscan", dir, "GRAIL_TEST_URL="+db.Config().ConnString(), "TEST_NAMESPACE="+ns)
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
 testNamedIndexes(t,conn)
 testNativeUpserts(t,conn)
 testXML(t,conn)
 testEnumDefaults(t,conn)
 testUUIDDefaults(t,conn)
 testFloatDefaults(t,conn)
 testDecimalDefaults(t,conn)
 testArrayDefaults(t,conn)
 testJSONDefaults(t,conn)
 zero,err:=ZeroInputs.Save(ctx,conn,ZeroInputs.New())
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
 if err:=Ranks.FindEach(ctx,conn,opts,func(row *Rank)error{
   seen++
   if seen>3||row.Score.Int.Int64()!=int64(seen){t.Fatal("wrong cursor",seen,row)}
   row.Score.Int.SetInt64(99)
   return nil
 });err!=nil||seen!=3{t.Fatal(seen,err)}
 opts.Start=&Rank{}
 if err:=Ranks.FindEach(ctx,conn,opts,func(*Rank)error{return nil});err==nil{t.Fatal("accepted NULL bound")}
 opts.Start=nil
 opts.Order=[]record.Order[Rank]{Ranks.Label.Asc()}
 if err:=Ranks.FindEach(ctx,conn,opts,func(*Rank)error{return nil});err==nil{t.Fatal("accepted nondefault operator class")}
 for _,n:=range []string{"order","MixedCase"}{if _,ok:=conn.TypeMap().TypeForName(os.Getenv("TEST_NAMESPACE")+"."+n);!ok{t.Fatalf("unregistered %s",n)}}
 rows,err:=conn.Query(ctx,"SELECT * FROM "+pgx.Identifier{os.Getenv("TEST_NAMESPACE"),"products"}.Sanitize())
 if err!=nil{t.Fatal(err)}
 r,err:=pgx.CollectOneRow(rows,pgx.RowToStructByName[Product])
 if err!=nil{t.Fatal(err)}
 if r.ID!=1 || *r.State!=StateInProgress || (*r.Tags)[0]!=StateLive || r.History.Lower.Int32!=2 ||
    r.Cost.Int.Int64()!=300 || r.Doubled.Int.Int64()!=600 || r.Data!=nil || r.SKU!=nil || r.CreatedAt==nil {
    t.Fatalf("incorrect record: %+v",r)
 }
 tx,err:=conn.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 defer tx.Rollback(ctx)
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
 Where(Products.History.Contains(3),Products.Search.Search("english","sky"),Products.Data.IsNull()))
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
 if _,err:=Products.Find(ctx,tx,created.ID);!errors.Is(err,pgx.ErrNoRows){t.Fatalf("missing: %v",err)}
 const org="org' OR true --"
 if _,err:=Memberships.Create(ctx,tx,Memberships.Org.Set(org),Memberships.Person.Set(4));err!=nil{t.Fatal(err)}
 if n,err:=Memberships.Where(Memberships.Org.ILike("ORG%").And(Memberships.Person.NotIn(1,2))).Count(ctx,tx);err!=nil||n!=1{t.Fatalf("text: %d %v",n,err)}
 m,err:=Memberships.Find(ctx,tx,org,4)
 if err!=nil||m.Org!=org||m.Person!=4{t.Fatalf("key: %+v %v",m,err)}
 if err:=tx.Rollback(ctx);err!=nil{t.Fatal(err)}
 if n,err:=Memberships.Count(ctx,conn);err!=nil||n!=0{t.Fatalf("escaped transaction: %d %v",n,err)}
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

// A type name can also identify an application enum, composite, or domain.
// Only the extension's own base type uses its pgx codec.
func TestExtensionIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := testdb.Postgres(t).Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `
        CREATE EXTENSION citext WITH SCHEMA pg_catalog;
        CREATE SCHEMA app;
        CREATE TYPE app.citext AS (value text);
        CREATE TYPE app.hstore AS ENUM ('one','two');
        CREATE DOMAIN app.ltree AS text;
        CREATE TABLE app.valid(address pg_catalog.citext);
        CREATE FUNCTION app.find_address(pg_catalog.citext) RETURNS SETOF app.valid
            LANGUAGE SQL AS $$SELECT * FROM app.valid$$;
        CREATE TABLE app.aliases(addresses pg_catalog.citext[]);
        CREATE TABLE app.ordinary(state app.hstore, path app.ltree);
        CREATE TABLE app.impostors(address app.citext);
        CREATE TABLE app.results(id int);
        CREATE FUNCTION app.by_address(app.citext) RETURNS SETOF app.results
            LANGUAGE SQL AS $$SELECT * FROM app.results$$;`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := schema.Inspect(ctx, conn.Conn(), "app")
	if err != nil || len(tables) != 5 {
		t.Fatal(err, len(tables))
	}
	for _, table := range tables {
		t.Run(table.Name, func(t *testing.T) {
			src, err := recordgen.PostgreSQL.Generate("models", []schema.Table{table}, recordgen.Options{Associations: true})
			switch table.Name {
			case "impostors", "results":
				if err == nil || !strings.Contains(err.Error(), "unsupported PostgreSQL type app.citext") {
					t.Fatalf("wanted unsupported composite, got %v", err)
				}
			case "ordinary":
				if err != nil || strings.Contains(string(src), "Codec{") || !strings.Contains(string(src), "type Hstore string") {
					t.Fatal(err, string(src))
				}
			case "valid", "aliases":
				if table.Columns[0].TypeExtension != "citext" || table.Name == "valid" && table.Functions[0].Arguments[0].TypeExtension != "citext" {
					t.Fatal("missing extension owner", table)
				}
				if err != nil || !strings.Contains(string(src), "pgtype.TextCodec{}") || strings.Contains(string(src), "conn.LoadTypes(") != (table.Name == "aliases") {
					t.Fatalf("wrong registration: %v", err)
				}
			}
		})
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
