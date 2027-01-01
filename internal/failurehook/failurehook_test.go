package failurehook_test

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/failurehook"
)

func TestNotify(t *testing.T) {
	failurehook.Notify(t.Context(), errors.New("no hook"))
	var got []error
	ctx := failurehook.With(t.Context(), func(err error) { got = append(got, err) })
	if failurehook.Installed(t.Context()) || !failurehook.Installed(ctx) {
		t.Error("wrong answer about the hook")
	}
	cause := errors.New("cause")
	failurehook.Notify(ctx, nil)
	failurehook.Notify(ctx, cause)
	if len(got) != 1 || !errors.Is(got[0], cause) {
		t.Fatal(got)
	}
}
