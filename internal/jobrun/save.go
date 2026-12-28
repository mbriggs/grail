package jobrun

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

const (
	saveTry   = 5 * time.Second
	savePause = 100 * time.Millisecond
	maxPause  = time.Second
)

// UnsavedError means that a handler with outside effects had finished, but its result
// couldn't be saved. The save may still have reached the database, since a lost reply looks
// the same. Its type is all that a production log shows.
type UnsavedError struct{ err error }

// Unsaved describes a failed save after such a handler.
func Unsaved(err error) error {
	if err == nil {
		return nil
	}
	return &UnsavedError{err}
}

func (e *UnsavedError) Error() string {
	return fmt.Sprintf("job: the handler finished, but its result may not be saved, so the job can run again: %v", e.err)
}

func (e *UnsavedError) Unwrap() error { return e.err }

// Save stores the result of a finished handler. It keeps trying until the claim runs out,
// because a job without a saved result runs again. Once ctx ends, it has five more seconds.
//
// Every try must start from the same decision, and be fenced by the claim's token.
func Save(ctx context.Context, until time.Time, try func(context.Context) error) error {
	saving, cancel := context.WithDeadline(context.WithoutCancel(ctx), until)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-saving.Done():
		case <-time.After(saveTry):
			cancel()
		}
	})
	defer stop()
	err := saveOnce(saving, try)
	if err == nil || !passing(err) {
		return err
	}
	for pause := savePause; ; pause = min(2*pause, maxPause) {
		select {
		case <-saving.Done():
			return err
		case <-time.After(pause):
		}
		// A claim that is gone now doesn't prove that an earlier try was saved. Clocks can
		// differ, and a dispatcher may have taken the claim back.
		if err = saveOnce(saving, try); err == nil || !passing(err) {
			return err
		}
	}
}

func saveOnce(ctx context.Context, try func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, saveTry)
	defer cancel()
	return try(ctx)
}

// passing reports an error that another try can get past: a lost connection, a server that
// restarts or fails over, or a conflict. An error without a code comes from the connection
// as a rule, so it counts too: another try costs little, and giving up runs the job twice.
func passing(err error) bool {
	if errors.Is(err, ErrClaimLost) {
		return false
	}
	if state, ok := errors.AsType[interface {
		error
		SQLState() string
	}](err); ok {
		code := state.SQLState()
		return slices.Contains([]string{"08", "40", "53", "57"}, code[:min(2, len(code))]) ||
			code == "55P03" || code == "25006"
	}
	causes, _ := errtree.Identities(err)
	for _, cause := range causes {
		if code := errtree.SQLiteCode(cause) & 255; code != 0 {
			return code == 5 || code == 6 || code == 9 // Busy, locked, or out of time.
		}
	}
	return true
}
