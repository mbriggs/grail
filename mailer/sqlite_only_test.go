//go:build grail_sqlite

package mailer_test

import (
	"testing"

	"github.com/mbriggs/grail/mailer"
)

var postgresCapture func(*testing.T)

var postgresMailbox func(*testing.T, []mailer.Message) string
