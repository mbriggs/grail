package chat

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/examples/once/accounts"
)

func TestMessagePrivileges(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	render := func(Post) ([]byte, error) { return []byte("post"), nil }
	if _, err := (Draft{Body: "original"}).Publish(ctx, db, 1, 2, render); err != nil {
		t.Fatal(err)
	}
	role := func(name string) accounts.Viewer {
		t.Helper()
		if _, err := db.Exec("UPDATE users SET role=? WHERE id=1", name); err != nil {
			t.Fatal(err)
		}
		v, err := accounts.CurrentViewer(ctx, db, token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	denied := func(v accounts.Viewer) {
		t.Helper()
		ref := MessageRef{Room: 1, ID: 1, Viewer: v}
		if allowed, err := ref.CanEdit(ctx, db); err != nil || allowed {
			t.Error("preflight", allowed, err)
		}
		detail, err := ref.Find(ctx, db)
		if err != nil || detail.CanAdminister || detail.Editor != "" {
			t.Error("editor", detail.CanAdminister, err)
		}
		reject := func(Post) ([]byte, error) { return nil, errors.New("unauthorized write reached renderer") }
		if _, err := ref.Update(ctx, db, Draft{Body: "replacement"}, reject); !errors.Is(err, accounts.ErrForbidden) {
			t.Error("update", err)
		}
		if _, err := ref.Destroy(ctx, db, reject); !errors.Is(err, accounts.ErrForbidden) {
			t.Error("destroy", err)
		}
	}
	admin := role("administrator")
	ref := MessageRef{Room: 1, ID: 1, Viewer: admin}
	if allowed, err := ref.CanEdit(ctx, db); err != nil || !allowed {
		t.Fatal("admin edit", allowed, err)
	}
	member := role("member")
	denied(admin)
	role("administrator")
	denied(member)
}
