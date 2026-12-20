package errtree

import (
	"errors"
	"testing"
)

type listError []string

func (listError) Error() string { return "non-comparable" }

type optionalCause struct{ error }

func (e *optionalCause) Unwrap() error { return e.error }

func TestSentinelIdentity(t *testing.T) {
	var chain error
	for range 64 {
		chain = &optionalCause{chain}
	}
	if _, n, complete := Inspect(chain); !complete || n != 64 {
		t.Fatal(n, complete)
	}
	if _, _, complete := Inspect(&optionalCause{chain}); complete {
		t.Fatal("accepted oversized chain")
	}
	sentinel := errors.New("pause")
	other := errors.New("pause")
	wrapped := errors.Join(sentinel)
	both := errors.Join(sentinel, other)
	rollback := &RollbackError{OpErr: other, RollbackErr: sentinel}
	if !Exact(sentinel, sentinel) || !Exact(nil, nil) || Exact(other, sentinel) || Exact(wrapped, sentinel) || Exact(listError{}, listError{}) {
		t.Fatal("sentinel identity changed")
	}
	if !Only(wrapped, sentinel) || Only(both, sentinel) || Only(rollback, sentinel) || Only(errors.Join(rollback), sentinel) || Only(other, sentinel) {
		t.Fatal("another failure escaped isolation")
	}
}

func TestRollbackCause(t *testing.T) {
	err := errors.New("commit")
	if !Single(errors.Join(err, nil), nil) || Single(errors.Join(err, errors.New("rollback")), nil) {
		t.Fatal("lost rollback cause")
	}
}

func TestCleanupCauses(t *testing.T) {
	operation, cleanup := errors.New("read"), errors.New("close")
	var result error
	Append(&result, nil)
	if result != nil {
		t.Fatal(result)
	}
	Append(&result, cleanup)
	Append(&result, nil)
	if !Exact(result, cleanup) {
		t.Fatal("single cleanup error lost its identity")
	}
	result = operation
	Append(&result, cleanup)
	if !errors.Is(result, operation) || !errors.Is(result, cleanup) || Only(result, operation) {
		t.Fatalf("cleanup hid an independent cause: %v", result)
	}
}

func TestRollbackDiagnostics(t *testing.T) {
	write := errors.New("write")
	rollback := errors.New("disconnect")
	err := &RollbackError{OpErr: write, RollbackErr: rollback}
	if err.Error() != "rollback failed: disconnect (operation: write)" || !errors.Is(err, rollback) || errors.Is(err, write) {
		t.Fatalf("lost rollback isolation: %v", err)
	}
}
