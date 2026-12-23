package web_test

import (
	"errors"
	"strings"
	"testing"
)

type testStream struct{ err error }

func (s testStream) SignedStream() (string, string, error) { return "Streams", "signed<", s.err }

func (builderPage) Stream() testStream { return testStream{} }
func (builderPage) Broken() testStream { return testStream{errors.New("undeclared")} }

func TestTurboStreamFrom(t *testing.T) {
	t.Parallel()
	const plain = `<turbo-cable-stream-source channel="Streams" signed-stream-name="signed&lt;"`
	for source, want := range map[string]string{
		`{{ TurboStreamFrom(data.Stream()) }}`:                                            plain + `></turbo-cable-stream-source>`,
		`{{ TurboStreamFrom(data.Stream(), refresh: "list") }}`:                           plain + ` data-refresh="list"></turbo-cable-stream-source>`,
		`{{ TurboStreamFrom(data.Stream(), refresh: "list", refresh_path: "/reviews") }}`: plain + ` data-refresh="list" data-refresh-path="/reviews"></turbo-cable-stream-source>`,
	} {
		if body := builderClient(t, source).Get("/reviews/new", 200).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s: %s", source, body)
		}
	}
	for _, source := range []string{
		`{{ TurboStreamFrom(data.Broken()) }}`,
		`{{ TurboStreamFrom(data.Stream(), refresh: "#list") }}`,
		`{{ TurboStreamFrom(data.Stream(), refresh: "list", refresh_path: "https://example.org") }}`,
	} {
		builderClient(t, source).Get("/reviews/new", 500)
	}
}
