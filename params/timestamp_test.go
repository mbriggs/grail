package params_test

import (
	"mime/multipart"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/params"
)

func TestTimestamp(t *testing.T) {
	const minute = "2024-02-29T07:20"
	for _, raw := range [][]string{nil, {minute, minute}, {""}, {"2024-02-29"}, {"2023-02-29T00:00"},
		{"2024-02-29T07:20:01.1234567890"}, {"2024-02-29T07:20:00+24:00"}, {"0001-01-01T00:00:00+01:00"},
		{"9999-12-31T23:59:59-01:00"}, {"2025-01-01T01:02:03,4Z"}, {"2025-01-01T02:30:00+01:60"}} {
		if _, err := params.Timestamp(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	type input struct {
		End   *time.Time `form:"end" control:"timestamp"`
		Start time.Time  `form:"start" control:"timestamp"`
	}
	s := params.Tagged[input]("visit").Must()
	got, err := s.Apply(input{}, url.Values{"visit[start]": {minute}, "visit[end]": {"2024-02-29T08:20:00.123456789+01:00"}})
	want := time.Date(2024, 2, 29, 7, 20, 0, 0, time.UTC)
	if err != nil || got.Start != want || got.End == nil || *got.End != want.Add(123456789*time.Nanosecond) {
		t.Fatal(got, err)
	}
	cleared, err := s.Apply(got, url.Values{"visit[end]": {""}})
	if err != nil || cleared.End != nil || cleared.Start != want {
		t.Fatal(cleared, err)
	}
	obj, ok := params.JSONObject([]byte(`{"start":"2024-02-29T07:20:00Z","end":null}`))
	next, err := s.ApplyJSON(got, obj)
	if !ok || err != nil || next != cleared {
		t.Fatal(next, err)
	}
	for _, data := range []string{`{"start":null}`, `{"end":12}`, `{"start":"2024-02-29"}`} {
		obj, _ := params.JSONObject([]byte(data))
		if next, err := s.ApplyJSON(got, obj); err == nil || next != got {
			t.Fatal(data, next, err)
		}
	}
	file := &multipart.Form{File: map[string][]*multipart.FileHeader{"visit[start]": {{Filename: "x"}}}}
	if next, err := s.ApplyMultipart(got, file); err == nil || next != got {
		t.Fatal("accepted timestamp upload", next, err)
	}
	if params.Tagged[struct {
		Name string `form:"name" control:"timestamp"`
	}]("visit").Err() == nil {
		t.Fatal("accepted timestamp on a string")
	}
}
