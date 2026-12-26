package job

import (
	"context"
	"testing"
)

// A worker doesn't start with a bad rule, so the error has to say where it is.
func TestRuleErrors(t *testing.T) {
	always := func(error) bool { return true }
	for want, rules := range map[string][]Rule[int]{
		`job: queue "letters": retry rule 0 needs a Name, which counts its attempts`: {{Match: always}},
		`job: queue "letters": rule 1 needs a Match`:                                 {{Name: "busy", Match: always}, {Name: "late"}},
		`job: queue "letters": retry rule "busy" can't have -2 attempts`:             {{Name: "busy", Match: always, Attempts: -2}},
		`job: queue "letters": two retry rules are named "busy"`:                     {{Name: "busy", Match: always}, {Name: "busy", Match: always}},
	} {
		handler := Runner[int]{Queue: "letters", Rules: rules}.Handle(func(context.Context, int64, int) error { return nil })
		if _, err := handler.Poll(nil); err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}
