//go:build grail_sqlite

package sqlitejob

import (
	"context"
	"testing"

	"github.com/mbriggs/grail/job"
)

var postgresDeferred func(*testing.T, string)

var postgresPrinter func(*testing.T, context.Context, job.Supervisor, job.Options) (context.Context, printer)
