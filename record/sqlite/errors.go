package sqlite

import "github.com/mbriggs/grail/record/core"

// ErrStale means an optimistic write found a changed or deleted record.
var ErrStale = core.ErrStale

// ErrTooManyRows indicates a second row in Sole or an ambiguous link deletion.
var ErrTooManyRows = core.ErrTooManyRows
