package migrate

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestInterleavedPlan(t *testing.T) {
	t.Parallel()
	fs := fstest.MapFS{}
	files := []Status{{Version: 1, Path: "first", Applied: true}, {Version: 2, Path: "branch"}, {Version: 3, Path: "last", Applied: true}}
	for i := range files {
		files[i].source = fs
		fs[files[i].Path] = &fstest.MapFile{Data: []byte("SELECT 1\n" + separator + "\nSELECT 2")}
	}
	steps, err := plan(files, request{action: redo, steps: 1})
	if err != nil {
		t.Fatal(err)
	}
	var got []Version
	for _, step := range steps {
		v := step.file.Version
		if step.down {
			v = -v
		}
		got = append(got, v)
	}
	if !slices.Equal(got, []Version{-3, 2, 3}) || !files[2].Applied {
		t.Fatal(got)
	}
}

func TestEmptyMigrationDirection(t *testing.T) {
	t.Parallel()
	file := Status{Path: "m", source: fstest.MapFS{"m": {Data: []byte(";\r\n" + separator + "\r\n" + disableTx + "\r\n;")}}}
	if _, err := readScript(file, false); err == nil {
		t.Fatal("accepted empty up")
	}
	if _, err := readScript(file, true); !errors.Is(err, ErrIrreversible) {
		t.Fatal(err)
	}
}

func FuzzReadScript(f *testing.F) {
	f.Add("SELECT 1", "DROP TABLE x", true)
	f.Add("SELECT 2", "", false)
	f.Add(disableTx, "a\r\n"+disableTx, false)
	f.Add(separator, "", true)
	f.Fuzz(func(t *testing.T, up, down string, disable bool) {
		// Wrap arbitrary multiline content after the start of SQL. A directive
		// inside the payload must survive, while a second separator is invalid.
		up = "SELECT $$\n" + up + "\n$$"
		down = "SELECT $$\n" + down + "\n$$"
		body := up + "\r\n" + separator + "\r\n"
		if disable {
			body += disableTx + "\r\n"
		}
		file := Status{Path: "m", source: fstest.MapFS{"m": {Data: []byte(body + down)}}}
		duplicate := false
		for line := range strings.SplitSeq(up+"\n"+down, "\n") {
			if strings.TrimSpace(line) == separator {
				duplicate = true
			}
		}
		for reverse, want := range []string{up, down} {
			s, err := readScript(file, reverse == 1)
			if duplicate {
				if err == nil {
					t.Fatal("accepted extra separator")
				}
				continue
			}
			if reverse == 1 && disable {
				want = disableTx + "\n" + want
			}
			want = strings.ReplaceAll(want, "\r\n", "\n")
			if err != nil || s.sql != want || s.outsideTx != (reverse == 1 && disable) {
				t.Fatalf("%+v %v", s, err)
			}
		}
	})
}

func FuzzSQLiteRebuildHeader(f *testing.F) {
	f.Add("From catalog (1)", true)
	f.Add("schema notes", false)
	f.Fuzz(func(t *testing.T, note string, reverse bool) {
		if strings.ContainsAny(note, "\r\n\x00") {
			return
		}
		const marker = "---- grail: sqlite-rebuild ----"
		header := "-- note: " + note + "\r\n/* generated\nheader */\r\n\t" + marker + "\r\nSELECT 1;"
		plain := "SELECT 'first line\n" + marker + "\nlast line';"
		up, down := header, plain
		if reverse {
			up, down = down, up
		}
		file := Status{Path: "m", source: fstest.MapFS{"m": {Data: []byte(up + "\r\n" + separator + "\r\n" + down)}}}
		for _, direction := range []bool{false, true} {
			s, err := readScript(file, direction)
			if err != nil || s.rebuild != (direction == reverse) {
				t.Fatalf("down=%t: %q (%v)", direction, s.sql, err)
			}
		}
	})
}

func TestDirectiveBoundaries(t *testing.T) {
	t.Parallel()
	const rebuild = "---- grail: sqlite-rebuild ----"
	for _, test := range []struct {
		body             string
		outside, rebuild bool
	}{
		{"/* note\n" + disableTx + "\n*/\nSELECT 1", false, false},
		{"/* outer /* inner */\n" + disableTx + "\n*/\nSELECT 1", false, false},
		{"/* SQLite literal /* */\n" + rebuild + "\nSELECT 1", false, true},
		{"/* note */\n" + disableTx + "\n" + rebuild + "\nSELECT 1", true, true},
	} {
		file := Status{Path: "m", source: fstest.MapFS{"m": {Data: []byte(test.body)}}}
		s, err := readScript(file, false)
		if err != nil || s.sql != test.body || s.outsideTx != test.outside || s.rebuild != test.rebuild {
			t.Fatalf("%q: %+v, %v", test.body, s, err)
		}
		if test.outside && test.rebuild && (change{script: s}).validateSQLite() == nil {
			t.Fatal("allowed a rebuild outside a transaction")
		}
	}
}

func FuzzSQLiteRollback(f *testing.F) {
	for _, name := range []string{"", "TO", "éTO", "/* TO */", "x; ROLLBACK", "x\" --\nTO"} {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if strings.ContainsRune(name, 0) {
			return
		}
		// Delimit the same arbitrary text as an identifier and as a comment.
		// Only a separate TO token may change the rollback target.
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		comment := "--" + strings.ReplaceAll(name, "\n", " ") + "\n"
		for _, prefix := range []string{"ROLLBACK ", "ROLLBACK TRANSACTION " + quoted + " "} {
			stmt := prefix + comment
			for _, scoped := range []bool{false, true} {
				body := stmt
				if scoped {
					body += "TO SAVEPOINT " + quoted
				}
				err := (change{script: script{sql: body + "; SELECT 1"}}).validateSQLite()
				if (err == nil) != scoped {
					t.Fatalf("scoped=%t, %q: %v", scoped, body, err)
				}
			}
		}
	})
}
