//go:build !grail_sqlite && !unix

package job

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (s ExecSupervisor) Run(context.Context, *pgxpool.Pool, ...Process) error {
	return s.Check()
}
