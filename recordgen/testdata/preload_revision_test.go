package models

import "testing"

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
