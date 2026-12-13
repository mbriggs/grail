package migrate

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestInterleavedPlan(t *testing.T) {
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

func FuzzReadScript(f *testing.F) {
	f.Add("SELECT 1", "DROP TABLE x", true)
	f.Add("SELECT 2", "", false)
	f.Fuzz(func(t *testing.T, up, down string, disable bool) {
		if strings.ContainsAny(up+down, "\r\n") || strings.Contains(up+down, separator) || strings.Contains(up+down, disableTx) {
			return
		}
		body := up + "\r\n" + separator + "\r\n"
		if disable {
			body += disableTx + "\r\n"
		}
		file := Status{Path: "m", source: fstest.MapFS{"m": {Data: []byte(body + down)}}}
		for _, reverse := range []bool{false, true} {
			s, err := readScript(file, reverse)
			want := strings.TrimSpace(up)
			if reverse {
				want = strings.TrimSpace(down)
			}
			if strings.Trim(want, "; \t") == "" {
				if err == nil || reverse && !errors.Is(err, ErrIrreversible) {
					t.Fatal(err)
				}
			} else if err != nil || s.sql != want || s.outsideTx != (reverse && disable) {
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
			if err != nil || s.rebuild() != (direction == reverse) {
				t.Fatalf("down=%t: %q (%v)", direction, s.sql, err)
			}
		}
	})
}
