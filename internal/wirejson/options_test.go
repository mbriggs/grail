package wirejson_test

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/signed"
)

// These values exercise defaults that changed between JSON versions. A
// rolling upgrade can read cached data and job payloads written by either.
func TestStoredJSON(t *testing.T) {
	type payload struct {
		Costs map[string]int
		Tags  []string
		Delay time.Duration
		Count int `json:",omitempty"`
		Key   [2]byte
	}
	want := payload{Delay: time.Second, Costs: map[string]int{"z": 1, "<a>": 2}, Key: [2]byte{3, 4}}
	old, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := (cache.JSON[payload]{}).Encode(want)
	if err != nil || string(cached) != string(old) {
		t.Fatalf("cache writes %q, want %q: %v", cached, old, err)
	}
	got, err := (cache.JSON[payload]{}).Decode(old)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("old cache entry: %v %v", got, err)
	}
	queued, err := jobrun.Encode(want)
	if err != nil || string(queued) != string(old) {
		t.Fatalf("job writes %q, want %q: %v", queued, old, err)
	}
	var job payload
	if err = jobrun.Decode(old, &job); err != nil || !reflect.DeepEqual(job, want) {
		t.Fatalf("old job: %v %v", job, err)
	}
	verifier, err := signed.New[payload]("", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	message, err := verifier.Sign(want, time.Time{})
	body, _, _ := strings.Cut(message, "--")
	if err != nil || body != base64.StdEncoding.EncodeToString(old) {
		t.Fatalf("signed value changed: %v", err)
	}
	if got, err := verifier.Verify(message); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("signed value: %v %v", got, err)
	}
}
