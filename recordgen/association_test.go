package recordgen_test

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

// A collection source and a scoped path must never expose join-table writes.
func TestThroughTypeErrors(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	for _, target := range []recordgen.Target{recordgen.PostgreSQL, recordgen.SQLite} {
		runCase(string(target), func(t *testing.T) {
			t.Parallel()
			checkThroughTypeErrors(t, target)
		})
	}
}
func checkThroughTypeErrors(t *testing.T, target recordgen.Target) {

	col := func(name string) schema.Column {
		if target == recordgen.SQLite {
			return schema.Column{Name: name, Type: "INTEGER"}
		}
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
	}
	fk := func(name, parent string) schema.ForeignKey {
		return schema.ForeignKey{Name: name, Columns: []string{name}, ReferencedTable: parent, ReferencedColumns: []string{"id"}}
	}
	data, err := target.Generate("models", []schema.Table{
		{Name: "people", Columns: []schema.Column{col("id")}},
		{Name: "posts", PrimaryKey: []string{"id"}, Columns: []schema.Column{col("id"), col("person_id"), col("editor_id")}, ForeignKeys: []schema.ForeignKey{fk("person_id", "people"), fk("editor_id", "people")}},
		{Name: "comments", Columns: []schema.Column{col("id"), col("post_id")}, ForeignKeys: []schema.ForeignKey{fk("post_id", "posts")}},
	}, recordgen.Options{Through: []recordgen.Through{
		{Owner: "people", Via: "PostsByPerson", Source: "Comments"},
		{Owner: "people", Via: "PostsByPerson", Source: "Editor"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, calls := filepath.Join(dir, "records.gen.go"), filepath.Join(dir, "calls.go")
	writeModelFile(t, dir, "records.gen.go", data)
	invalid := `package models
import ("github.com/mbriggs/grail/record"; "github.com/mbriggs/grail/arel")
var _ arel.Predicate[Post] = Posts.ID.Eq(1)
var _ = Posts.Where(arel.Column[*Comment, int64]("id").Eq(1))
var _, _ = Posts.Find(nil, nil, "wrong key")
var _, _ = Posts.Update(nil, nil, 1, Comments.ID.Set(1))
var _, _ = Posts.Where(Posts.ID.Eq(1)).Destroy(nil, nil, 1)
var _, _ = People.Find(nil, nil, 1)
var _ = Posts.Diff(&Post{}, &Comment{})
var _, _ = Posts.Original(Comment{})
var _ = Posts.Changes(Post{}).Changed(Comments.ID)
var _ = People.PostsByPerson.For(&Person{}).Where(Posts.ID.Eq(1)).Save
var _ = People.PostsByPerson.Where(Posts.ID.Eq(1)).For(&Person{}).Create
var _ = People.CommentsThroughPostsByPerson.For(&Person{}).Update
var _ = Posts.Person.For(&Post{}).Save
var _,_ = People.PostsByPerson.For(&Person{}).Save(nil,nil,Comment{})
var _ = People.CommentsThroughPostsByPerson.CreateLink
var _ = People.EditorsThroughPostsByPerson.WhereThrough(Posts.ID.Eq(1)).DeleteLinks
var _ = People.CommentsThroughPostsByPerson.WhereThrough(Comments.ID.Eq(1))
var _ = People.CommentsThroughPostsByPerson.Where(Posts.ID.Eq(1))
var _ = Posts.Preload(People.CommentsThroughPostsByPerson)
var _ = People.EditorsThroughPostsByPerson.DeleteLinks
var _ = record.Row[Post]{Comments.ID.Set(1)}
var _ = record.Targets[Post]{People.ID}
var _, _ = Posts.UpsertAll(nil,nil,[]record.Row[Comment]{},record.UpsertOptions[Post]{})
func wrongProjection(){ stmt,_:=Posts.BuildInsert(nil,record.InsertOptions[Post]{}); _=stmt.Returning(Comments.ID) }
`
	writeModelFile(t, dir, "calls.go", []byte(invalid))
	out, err := testcases.GoCommand(t.Context(), "test", "-gcflags=-e", src, calls).CombinedOutput()
	if err == nil {
		t.Fatal("invalid through queries compiled")
	}
	for i := 3; i <= strings.Count(invalid, "\n"); i++ {
		if !strings.Contains(string(out), fmt.Sprintf("calls.go:%d:", i)) {
			t.Fatalf("missing diagnostic for line %d: %s", i, out)
		}
	}
}

func TestAssociationNames(t *testing.T) {
	c := func(name string) schema.Column {
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
	}
	for _, name := range []string{"_id", "count_column_id"} {
		_, err := recordgen.PostgreSQL.Generate("models", []schema.Table{
			{Name: "people", Columns: []schema.Column{c("id")}},
			{Name: "jobs", Columns: []schema.Column{c("count"), c(name)}, ForeignKeys: []schema.ForeignKey{{Columns: []string{name}, ReferencedTable: "people", ReferencedColumns: []string{"id"}}}},
		}, recordgen.Options{Associations: true})
		if err != nil {
			t.Error(name, err)
		}
	}
}

func TestGroupingFieldNames(t *testing.T) {
	for name, want := range map[string]string{"group_by": "GroupByColumn", "having": "HavingColumn"} {
		if got := recordgen.QueryField(name); got != want {
			t.Fatal(name, got, want)
		}
	}
}

// A second key to the same table mustn't quietly change what a name means. Both reverse
// names say their key, so code that used the plain name stops compiling.
func TestSiblingKeyNames(t *testing.T) {
	t.Parallel()
	generate := func(paths []recordgen.Through, keys ...string) (string, error) {
		invoices := schema.Table{Name: "invoices"}
		for _, key := range keys {
			columns, referenced := strings.Split(key, " "), []string{"id"}
			if len(columns) == 2 {
				referenced = []string{"shop_id", "id"}
			}
			invoices.ForeignKeys = append(invoices.ForeignKeys, schema.ForeignKey{Columns: columns, ReferencedTable: "users", ReferencedColumns: referenced})
			for _, column := range columns {
				if !slices.ContainsFunc(invoices.Columns, func(c schema.Column) bool { return c.Name == column }) {
					invoices.Columns = append(invoices.Columns, schema.Column{Name: column, Type: "INTEGER"})
				}
			}
		}
		code, err := recordgen.SQLite.Generate("models", []schema.Table{
			{Name: "users", Columns: []schema.Column{{Name: "id", Type: "INTEGER"}, {Name: "shop_id", Type: "INTEGER"}}}, invoices,
		}, recordgen.Options{Associations: true, Through: paths})
		return string(code), err
	}
	for _, tc := range []struct{ keys, want string }{
		{"approver_id", "Invoice.Approver User.Invoices"},
		{"approver_id,user_id", "Invoice.Approver Invoice.User User.InvoicesByApprover User.InvoicesByUser"},
		{"user_id,approver_id", "Invoice.Approver Invoice.User User.InvoicesByApprover User.InvoicesByUser"},
		{"shop_id buyer_id", "Invoice.User User.Invoices"},
		{"shop_id buyer_id,shop_id seller_id", "Invoice.Buyer Invoice.Seller User.InvoicesByBuyer User.InvoicesBySeller"},
		{"sender_code,recipient_code", "Invoice.RecipientCodeAssociation Invoice.SenderCodeAssociation User.InvoicesByRecipientCode User.InvoicesBySenderCode"},
		{"shop_id buyer_id,shop_id seller_id,shop_id approver_id", "Invoice.Approver Invoice.Buyer Invoice.Seller User.InvoicesByApprover User.InvoicesByBuyer User.InvoicesBySeller"},
		{"shop_id buyer_id,shop_id seller_id,old_shop_id seller_id", "Invoice.OldShopSeller Invoice.ShopBuyer Invoice.ShopSeller User.InvoicesByOldShopSeller User.InvoicesByShopBuyer User.InvoicesByShopSeller"},
		{"user_id,shop_id user_id", "Invoice.ShopUser Invoice.User User.InvoicesByShopUser User.InvoicesByUser"},
	} {
		code, err := generate(nil, strings.Split(tc.keys, ",")...)
		if err != nil {
			t.Fatal(tc.keys, err)
		}
		var names []string
		for _, match := range regexp.MustCompile(`record\.NewAssociation\("([^"]+)"`).FindAllStringSubmatch(code, -1) {
			names = append(names, match[1])
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != tc.want {
			t.Errorf("%s\ngot  %s\nwant %s", tc.keys, got, tc.want)
		}
	}
	if _, err := generate(nil, "user_id", "user_id"); err == nil || !strings.Contains(err.Error(), "invoices: the foreign keys on user_id and user_id would both be called User") {
		t.Error("two keys with one name:", err)
	}
	elsewhere := func(column string) schema.ForeignKey {
		return schema.ForeignKey{Columns: []string{column}, ReferencedTable: "users", ReferencedColumns: []string{"email"}}
	}
	if _, err := recordgen.SQLite.Generate("models", []schema.Table{{Name: "invoices",
		Columns:     []schema.Column{{Name: "buyer", Type: "TEXT"}, {Name: "seller", Type: "TEXT"}},
		ForeignKeys: []schema.ForeignKey{elsewhere("buyer"), elsewhere("seller")},
	}}, recordgen.Options{Associations: true}); err != nil {
		t.Error("two keys to a table in another package:", err)
	}
	path := []recordgen.Through{{Owner: "users", Via: "Invoices", Source: "Approver"}}
	if _, err := generate(path, "approver_id", "user_id"); err == nil || !strings.Contains(err.Error(), "unknown association Invoices on users") {
		t.Error("a through path kept its old meaning:", err)
	}
}
