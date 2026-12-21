//go:build !unix

package job

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/record"
)

// Check reports that process supervision requires Unix.
func (s ExecSupervisor) Check(...Process) error {
	return errors.New("job: ExecSupervisor requires Unix")
}

func (s ExecSupervisor) Run(context.Context, record.DB, ...Process) error { return s.Check() }
