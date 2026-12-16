//go:build !unix

package job

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (s ExecSupervisor) Run(context.Context, *pgxpool.Pool, ...Process) error {
	return s.Check()
}

// Check reports that process supervision requires Unix.
func (s ExecSupervisor) Check(...Process) error {
	return errors.New("job: ExecSupervisor requires Unix")
}
