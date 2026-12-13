package job

import (
	"errors"
	"time"
)

// ExecSupervisor isolates each named service in a fresh invocation of the
// current executable. The application must rebuild the same configuration in
// every invocation and return from main after Run returns. Unix only.
type ExecSupervisor struct {
	Supervisor
	BootTimeout     time.Duration // Registration and start hooks. Default five minutes.
	ShutdownTimeout time.Duration // Hard deadline for a child to exit. Default 35 seconds.
}

var (
	ErrBootTimeout     = errors.New("job: service failed to finish booting in time")
	ErrShutdownTimeout = errors.New("job: service failed to drain in time")
)
