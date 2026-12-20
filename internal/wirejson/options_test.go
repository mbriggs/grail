package wirejson_test

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/signed"
)

func TestStoredJSON(t *testing.T) {
	type payload struct {
		Costs map[string]int
		Tags  []string
		Delay time.Duration
		Count int `json:",omitempty"`
		Key   [2]byte
	}
	want := payload{Delay: time.Second, Costs: map[string]int{"z": 1, "<a>": 2}, Key: [2]byte{3, 4}}
	wire := []byte(`{"Costs":{"<a>":2,"z":1},"Tags":null,"Delay":1000000000,"Count":0,"Key":"AwQ="}`)
	cached, err := (cache.JSON[payload]{}).Encode(want)
	if err != nil || string(cached) != string(wire) {
		t.Fatalf("cache writes %q, want %q: %v", cached, wire, err)
	}
	got, err := (cache.JSON[payload]{}).Decode(wire)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("cache entry: %v %v", got, err)
	}
	queued, err := jobrun.Encode(want)
	if err != nil || string(queued) != string(wire) {
		t.Fatalf("job writes %q, want %q: %v", queued, wire, err)
	}
	var job payload
	if err = jobrun.Decode(wire, &job); err != nil || !reflect.DeepEqual(job, want) {
		t.Fatalf("job: %v %v", job, err)
	}
	verifier, err := signed.New[payload]("", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	message, err := verifier.Sign(want, time.Time{})
	body, _, _ := strings.Cut(message, "--")
	if err != nil || body != base64.StdEncoding.EncodeToString(wire) {
		t.Fatalf("signed value changed: %v", err)
	}
	if got, err := verifier.Verify(message); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("signed value: %v %v", got, err)
	}
}
