package models

import (
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestPhotoTableCopy(t *testing.T) {
	query := func() (string, []any, error) {
		return Photos.Where(Photos.OriginalColumn.Eq([]byte("large"))).Order(Photos.ID.Desc()).Limit(1).SQL()
	}
	before, args, err := query()
	if err != nil {
		t.Fatal(err)
	}
	local := Photos
	local.OriginalColumn = local.Preview
	local.Relation = local.None()
	if local.OriginalColumn == Photos.OriginalColumn || !local.Query().IsNone() {
		t.Fatal("expected changes on the local table only")
	}
	after, params, err := query()
	if err != nil || before != after || !reflect.DeepEqual(args, params) {
		t.Fatal(before, args, after, params, err)
	}
}

func TestPhotoOriginal(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	photo, err := Photos.Preload(Photos.Profile).Order(Photos.ID.Asc()).First(ctx, conn)
	if err != nil || photo.Profile == nil || photo.Preview == nil {
		t.Fatal("expected a photo with profile and preview", err)
	}
	photo.Original[0] = 'L'
	before, ok := Photos.Original(photo)
	if !ok || before.Profile != nil || before.revision != nil || string(before.Original) != "large" || before.Preview == nil || string(*before.Preview) != "small" {
		t.Fatal("expected an independent baseline without preloads")
	}
	before.Original[0] = 'L'
	(*before.Preview)[0] = 'S'
	diff := Photos.Changes(photo)
	if !diff.Changed(Photos.OriginalColumn) || diff.Changed(Photos.Preview) || string(*photo.Preview) != "small" {
		t.Fatal("mutating the returned original changed the row or its revision", diff.Names())
	}
}

// The same check runs on a direct preload and a collection's inverse.
func checkPreloadRevision(t *testing.T, post Post) {
	t.Helper()
	if post.Editor == nil || post.EditorID == nil || *post.EditorID != 2 || post.Editor.ManagerID == nil || *post.Editor.ManagerID != 1 {
		t.Fatal("expected post edited by person 2 reporting to person 1")
	}
	*post.Editor.ManagerID = 3
	if !People.Changes(*post.Editor).Changed(People.ManagerID) || Posts.Changes(post).Any() {
		t.Fatal("editing the person should only dirty the person")
	}
	*post.EditorID = 1
	before, tracked := Posts.Original(post)
	editor, loaded := People.Original(*post.Editor)
	if !tracked || before.Editor != nil || before.EditorID == nil || *before.EditorID != 2 || !Posts.Changes(post).Changed(Posts.EditorID) {
		t.Fatal("post lost its original foreign key or retained its editor")
	}
	if !loaded || editor.ManagerID == nil || *editor.ManagerID != 1 || editor.PostsByEditor != nil {
		t.Fatal("editor lost its original manager or retained the posts")
	}
}
