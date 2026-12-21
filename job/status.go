package job

import "github.com/mbriggs/grail/internal/jobrun"

// Stats is a queue snapshot at a single database timestamp.
type Stats = jobrun.Stats

// Failure describes one terminal PostgreSQL job attempt.
type Failure = jobrun.Failure

// FailureID identifies an individual terminal attempt, even across retries.
type FailureID = jobrun.PostgresFailureID

// DispatcherStatus describes active dispatch and maintenance settings.
type DispatcherStatus = jobrun.DispatcherStatus

// SQLiteService supplies scheduler or dispatcher operations to SQLiteProcess.
type SQLiteService = jobrun.SQLiteService
