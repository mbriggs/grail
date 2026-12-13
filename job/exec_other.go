//go:build !unix

package job

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (s ExecSupervisor) Run(context.Context, *pgxpool.Pool, ...Process) error {
	return errors.New("job: ExecSupervisor requires Unix")
}
