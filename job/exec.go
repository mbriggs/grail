package job

import (
	"errors"
	"fmt"
	"time"
)

// ExecSupervisor isolates each named service in a fresh invocation of the
// current executable. The application must rebuild the same configuration in
// every invocation and return from main after Run returns. Unix only.
type ExecSupervisor struct {
	Supervisor
	BootTimeout time.Duration // Registration and worker readiness. Default five minutes.
	// ShutdownTimeout is when a child that hasn't exited is killed. It has to be longer than
	// every Worker.Grace. Zero allows the longest Grace and 30 seconds more.
	ShutdownTimeout time.Duration
}

// cleanupTime is for what follows Grace: rolling back, saving results, deregistering and
// closing the application's pools.
const cleanupTime = 30 * time.Second

func shutdownTimeout(set time.Duration, children []Process) (time.Duration, error) {
	var grace time.Duration
	for _, p := range children {
		grace = max(grace, p.grace)
	}
	if set == 0 {
		set = grace + cleanupTime
	}
	if set <= grace {
		return 0, fmt.Errorf("job: ShutdownTimeout %v must be longer than the worker's Grace, %v", set, grace)
	}
	return set, nil
}

var (
	errBootTimeout     = errors.New("job: service failed to finish booting in time")
	errShutdownTimeout = errors.New("job: service failed to drain in time")
)
