package mcp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/record"
)

func search(ctx context.Context, db record.DB) ([]int64, error) {
	return record.Collect(ctx, db, `SELECT id FROM items WHERE state='open' ORDER BY id`, nil, func(row record.Scanner) (int64, error) {
		var id int64
		err := row.Scan(&id)
		return id, err
	})
}

// sweep closes every open item, found by the preview.
func sweep(after func(context.Context, record.DB) error) mcp.Write[caller, mcp.None, noArgs] {
	return mcp.Write[caller, mcp.None, noArgs]{Tool: "sweep", Description: "Closes the open items", Scope: "items.write", Safety: mcp.Destructive,
		Preview: func(ctx context.Context, db record.DB, _ caller, _ mcp.None, _ noArgs) (mcp.Preview, error) {
			ids, err := search(ctx, db)
			if err == nil && after != nil {
				err = after(ctx, db)
			}
			return mcp.Preview{Counts: map[string]any{"items": len(ids)}, Targets: ids, Run: func(ctx context.Context, tx record.Tx) (map[string]any, error) {
				for _, id := range ids {
					if _, runErr := tx.Exec(ctx, `UPDATE items SET state='closed' WHERE id=$1`, id); runErr != nil {
						return nil, runErr
					}
				}
				return map[string]any{"closed": len(ids)}, nil
			}}, err
		}}
}

// A search that finds nothing usually returns a nil slice, which is no mistake.
func TestPreviewTargetsNothingFound(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		for name, targets := range map[string]any{"nil": []int64(nil), "nil structs": []item(nil), "empty": []int64{}} {
			set := settings()
			set.DB, set.Now, set.AllowAgentConfirm = s.db, s.now, true
			w := sweep(nil)
			w.Preview = func(context.Context, record.DB, caller, mcp.None, noArgs) (mcp.Preview, error) {
				return mcp.Preview{Targets: targets, Run: func(context.Context, record.Tx) (map[string]any, error) { return map[string]any{"closed": 0}, nil }}, nil
			}
			s.server = serve(t, set, w)
			first := call(t, s, editor, "sweep", `{}`)
			token, _ := first.Text["confirm"].(string)
			if token == "" {
				t.Error(name, first.Body)
				continue
			}
			if done := call(t, s, editor, "sweep", `{"confirm":"`+token+`"}`); done.Text["closed"] != 0.0 {
				t.Error(name, done.Body)
			}
		}
	})
}

// A write changes just what its preview found.
func TestPreviewTargets(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		var late bool
		set := settings()
		set.DB, set.Now, set.AllowAgentConfirm = s.db, s.now, true
		s.server = serve(t, set, sweep(func(ctx context.Context, db record.DB) error {
			if !late {
				return nil
			}
			_, err := db.Exec(ctx, `UPDATE items SET state='open' WHERE id=1`)
			return err
		}))
		s.exec(t, `UPDATE items SET state='closed'`)
		s.exec(t, `UPDATE items SET state='open' WHERE id=1`)
		first := call(t, s, editor, "sweep", `{}`)
		token, _ := first.Text["confirm"].(string)
		if token == "" || first.Text["preview"].(map[string]any)["Targets"] != nil {
			t.Fatal(first.Body)
		}
		// Another item takes its place, so the text and the count are the same.
		s.exec(t, `UPDATE items SET state='closed' WHERE id=1`)
		s.exec(t, `UPDATE items SET state='open' WHERE id=2`)
		moved := call(t, s, editor, "sweep", `{"confirm":"`+token+`"}`)
		if open, err := search(t.Context(), s.db); moved.Text["code"] != "preview_changed" || err != nil || len(open) != 1 {
			t.Fatal(moved.Body, open, err)
		}
		// One that starts to match after the preview has searched stays as it is.
		late = true
		done := call(t, s, editor, "sweep", `{"confirm":"`+moved.Text["confirm"].(string)+`"}`)
		if open, err := search(t.Context(), s.db); done.Text["closed"] != 1.0 || err != nil || len(open) != 1 || open[0] != 1 {
			t.Fatal(done.Body, open, err)
		}
		if again := call(t, s, editor, "sweep", `{"confirm":"`+moved.Text["confirm"].(string)+`"}`); again.Text["replayed"] != true {
			t.Fatal("ran twice", again.Body)
		}
	})
}

// A write with two Runs, none, or one without Targets fails before anyone is asked.
func TestPreviewRunMistake(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		run := func(context.Context, record.Tx, caller, mcp.None, noArgs) (map[string]any, error) { return nil, nil }
		twice, none := sweep(nil), sweep(nil)
		twice.Run = run
		none.Preview = func(context.Context, record.DB, caller, mcp.None, noArgs) (mcp.Preview, error) {
			return mcp.Preview{}, nil
		}
		untold := sweep(nil)
		untold.Preview = func(context.Context, record.DB, caller, mcp.None, noArgs) (mcp.Preview, error) {
			return mcp.Preview{Run: func(context.Context, record.Tx) (map[string]any, error) { return nil, nil }}, nil
		}
		hidden := sweep(nil)
		hidden.Preview = func(context.Context, record.DB, caller, mcp.None, noArgs) (mcp.Preview, error) {
			return mcp.Preview{Targets: []struct{ id int64 }{{1}}, Run: func(context.Context, record.Tx) (map[string]any, error) { return nil, nil }}, nil
		}
		empty := sweep(nil)
		empty.Preview = func(context.Context, record.DB, caller, mcp.None, noArgs) (mcp.Preview, error) {
			return mcp.Preview{Targets: (*item)(nil), Run: func(context.Context, record.Tx) (map[string]any, error) { return nil, nil }}, nil
		}
		for name, w := range map[string]mcp.Write[caller, mcp.None, noArgs]{"both": twice, "neither": none, "no targets": untold, "unexported fields": hidden, "a nil pointer": empty} {
			set := settings()
			set.DB, set.Now, set.AllowAgentConfirm = s.db, s.now, true
			s.server = serve(t, set, w)
			before := s.reported.Load()
			if a := call(t, s, editor, "sweep", `{}`); !strings.Contains(a.Body, "Internal error") || s.reported.Load() != before+1 {
				t.Error(name, a.Body)
			}
		}
	})
}
