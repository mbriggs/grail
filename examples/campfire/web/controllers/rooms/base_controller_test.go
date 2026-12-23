package rooms

import (
	"database/sql"
	"errors"
	"testing"
)

// Restoring a snapshot's connection can fail after the room lookup finds nothing.
func TestRoomResultKeepsCleanupFailure(t *testing.T) {
	failure := errors.Join(sql.ErrNoRows, errors.New("restore failed"))
	if page, err := new(BaseController).roomResult(nil, failure); page != nil || !errors.Is(err, failure) {
		t.Fatal("hid the cleanup failure", err)
	}
}
