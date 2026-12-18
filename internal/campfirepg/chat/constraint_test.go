package chat

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/record"
)

func TestUniqueConflict(t *testing.T) {
	const name = "users_email_address_key"
	pg := &pgconn.PgError{Code: record.UniqueViolation, SchemaName: "public", TableName: "users", ConstraintName: name}
	err := fmt.Errorf("create user: %w", pg)
	if !uniqueConflict(err, "users", name) || !uniqueConflict(errors.Join(err, nil), "users", name) {
		t.Fatal("lost wrapped violation")
	}
	if uniqueConflict(err, "avatars", name) || uniqueConflict(err, "users", "users_pkey") ||
		uniqueConflict(errors.Join(err, errors.New("rollback failed")), "users", name) {
		t.Fatal("misattributed database failure")
	}
}
