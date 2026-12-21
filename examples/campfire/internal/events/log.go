// Package events wires Campfire's local wakeups to its retained message log.
package events

import (
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
)

// Store pairs the application database with its process-local listener.
// Commands and jobs running outside the web process leave Hub nil.
type Store struct {
	DB  record.DB
	Hub *cable.Hub
}

func (s Store) Log() cable.Log { return cable.Log{DB: s.DB, Hub: s.Hub} }

// In keeps broadcasts on the transaction that changed the room.
func (s Store) In(tx record.Tx) Write {
	return Write{Tx: tx, hub: s.Hub}
}

// Write carries the original managed transaction through a change. Jobs and
// model writes use Tx directly, so the adapter retains transaction ownership.
type Write struct {
	Tx  record.Tx
	hub *cable.Hub
}

func (w Write) Log() cable.Log {
	return cable.Log{DB: w.Tx, Hub: w.hub}
}
