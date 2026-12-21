package job

import (
	"encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/testcases"
)

type person struct{ Name string }
type personRef = Reference[person, int64]

type badArgument struct{}

func (badArgument) MarshalJSON() ([]byte, error) { panic("bad value") }
func (*badArgument) UnmarshalJSON([]byte) error  { panic("bad input") }

func TestReferenceInvalidDecoder(t *testing.T) {
	t.Parallel()
	var v badArgument
	err := unmarshalPayload([]byte("{}"), &v)
	if !errors.Is(err, ErrDeserialization) || !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(err)
	}
}

// Decode directly so the worker's panic recovery cannot hide decoder bugs.
func FuzzArguments(f *testing.F) {
	for _, raw := range []string{
		"null", "9007199254740993", "{}",
		"\x00", "\\u0000", "\\\x00", "\\u0000\x00",
		`{"begin":null,"end":3,"exclude_end":true}`,
		`{"begin":1,"exclude_end":false}`,
		`{"value":"2025-11-02T01:30:00-04:00","time_zone":"America/New_York"}`,
		`{"value":"0000-01-01T00:00:00Z","time_zone":"UTC"}`,
		`{"value":"9999-12-31T23:59:59Z","time_zone":"UTC"}`,
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 8192 {
			return
		}
		_, err := marshalPayload(raw)
		if errors.Is(err, ErrSerialization) != (!utf8.ValidString(raw) || strings.ContainsRune(raw, 0)) {
			t.Fatalf("JSONB string %q: %v", raw, err)
		}
		var ref personRef
		var key *int64
		valid := json.Unmarshal([]byte(raw), &key) == nil && key != nil
		if ok := json.Unmarshal([]byte(raw), &ref) == nil; ok != valid || ok && (ref.Record != nil || ref.key != *key || !ref.set) {
			t.Fatal("reference changed key or accepted missing key")
		}
		var span testcases.Range[int64]
		if json.Unmarshal([]byte(raw), &span) == nil {
			wire, err := json.Marshal(span)
			var again testcases.Range[int64]
			if err != nil || json.Unmarshal(wire, &again) != nil || !reflect.DeepEqual(span, again) {
				t.Fatalf("range round trip: %s, %v", wire, err)
			}
		}
		var at calendar.ZonedTime
		if json.Unmarshal([]byte(raw), &at) == nil {
			wire, err := json.Marshal(at)
			var again calendar.ZonedTime
			if err != nil || json.Unmarshal(wire, &again) != nil || !again.Equal(at.Time) || again.Location().String() != at.Location().String() {
				t.Fatalf("zoned time round trip: %s, %v", wire, err)
			}
		}
	})
}

func TestZonedTimeUTCOverflow(t *testing.T) {
	for _, stamp := range []string{"0000-01-01T00:00:00+00:01", "9999-12-31T23:59:59-00:01"} {
		at := calendar.ZonedTime{Time: time.Unix(123, 0).UTC()}
		before := at
		err := unmarshalPayload([]byte(`{"value":"`+stamp+`","time_zone":"UTC"}`), &at)
		if !errors.Is(err, ErrInvalidPayload) || at != before {
			t.Fatal(stamp, at, err)
		}
	}
}

func TestReferenceMixedFailure(t *testing.T) {
	cleanup := errors.New("cleanup failed")
	failure := errors.Join(pgx.ErrNoRows, cleanup)
	r := Ref[person](1)
	r.Record = &person{"stale"}
	err := r.Resolve(func(int) (person, error) { return person{}, failure })
	if r.Record != nil || errors.Is(err, ErrRecordNotFound) || !errors.Is(err, cleanup) {
		t.Fatalf("single lookup classified a mixed failure as missing: %v", err)
	}
	refs := []Reference[person, int]{r}
	err = ResolveMany(refs, func([]int) (map[int]*person, error) { return nil, failure })
	if errors.Is(err, ErrRecordNotFound) || !errors.Is(err, cleanup) {
		t.Fatalf("batch lookup classified a mixed failure as missing: %v", err)
	}
}
