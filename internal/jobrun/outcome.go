package jobrun

import "errors"

// ErrOutcomeUnknown parks a job: repeating its call could repeat the effect.
var ErrOutcomeUnknown = errors.New("job: outcome unknown")
