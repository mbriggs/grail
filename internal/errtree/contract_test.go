package errtree

import (
	"errors"
	"testing"
)

func TestRollbackCause(t *testing.T) {
	err := errors.New("commit")
	if !Single(errors.Join(err, nil), nil) || Single(errors.Join(err, errors.New("rollback")), nil) {
		t.Fatal("lost rollback cause")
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
