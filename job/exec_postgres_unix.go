//go:build !grail_sqlite && unix

package job

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run owns INT, TERM and QUIT in a standalone worker command. Cancellation,
// INT and TERM drain the children. QUIT immediately kills them. A child that
// exits while the supervisor is running is reaped before its replacement starts.
func (s ExecSupervisor) Run(ctx context.Context, db *pgxpool.Pool, children ...Process) error {
	return s.runExec(ctx, postgresProcesses{db}, children)
}
