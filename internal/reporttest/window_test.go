package reporttest

import (
	"context"
	"encoding/json"
	"testing"
)

// Establish the JSON baseline independently of the two queue adapters.
func TestWindowJSON(t *testing.T) {
	Windows(t, func(handle Handler) Queue {
		raw := []byte(Stored)
		return Queue{
			Enqueue: func(w Window) error {
				var err error
				raw, err = json.Marshal(w)
				return err
			},
			Poll: func(ctx context.Context) (bool, error) {
				var w Window
				if err := json.Unmarshal(raw, &w); err != nil {
					return false, err
				}
				return true, handle(ctx, 1, w)
			},
		}
	})
}
