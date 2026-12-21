package migrate

import (
	"fmt"
	"slices"

	"github.com/mbriggs/grail/internal/assert"
)

type action int

const (
	latest action = iota
	target
	forward
	rollback
	up
	down
	redo
	redoOne
)

type request struct {
	action  action
	version Version
	steps   int
}

type change struct {
	script
	file Status
	down bool
}

// Decide the complete sequence before executing any SQL. Redo is Rails'
// rollback followed by migrate, including any previously pending files.
func plan(files []Status, r request) ([]change, error) {
	changes, err := planChanges(files, r)
	if err != nil {
		return nil, err
	}
	checkOrder(changes)
	for i, c := range changes {
		s, err := readScript(c.file, c.down)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.file.Path, err)
		}
		changes[i].script = s
	}
	return changes, nil
}

func planChanges(files []Status, r request) ([]change, error) {
	var current Version
	var selected Status
	for _, f := range files {
		if f.Applied {
			current = f.Version
		}
		if f.Version == r.version {
			selected = f
		}
	}
	if err := r.validate(selected); err != nil {
		return nil, err
	}
	var changes []change
	switch r.action {
	case up, down, redoOne:
		if selected.Applied && r.action != up {
			changes = append(changes, change{file: selected, down: true})
		}
		if r.action == redoOne || r.action == up && !selected.Applied {
			changes = append(changes, change{file: selected})
		}
		return changes, nil
	case latest, target, forward, rollback, redo:
		return planRange(files, r, current)
	}
	return nil, fmt.Errorf("unknown migration action %d", r.action)
}
func (r request) validate(selected Status) error {
	switch r.action {
	case latest:
		return nil
	case up, down, redoOne, target:
		if selected.Path == "" && !(r.action == target && r.version == 0) {
			return fmt.Errorf("unknown migration version %d", r.version)
		}
	case forward, rollback, redo:
		if r.steps <= 0 {
			return fmt.Errorf("steps must be positive")
		}
	}

	return nil
}
func planRange(files []Status, r request, current Version) ([]change, error) {
	var changes []change
	// Like Rails, a target selects exactly one direction. Only redo
	// continues into the forward pass after rolling back.
	if r.action == rollback || r.action == redo || r.action == target && r.version < current {
		var err error
		files, changes, err = rollbackPlan(files, r)
		if err != nil || r.action != redo {
			return changes, err
		}
	}
	return appendForward(changes, files, r), nil
}
func appendForward(changes []change, files []Status, r request) []change {
	for _, f := range files {
		if r.action == target && f.Version > r.version {
			break
		}
		if f.Applied {
			continue
		}
		changes = append(changes, change{file: f})
		if r.action == forward && len(changes) == r.steps {
			break
		}
	}
	return changes
}

// A redo plans its forward steps against a private copy of the rolled-back history.
func rollbackPlan(files []Status, r request) ([]Status, []change, error) {
	var changes []change
	if r.action == redo {
		files = slices.Clone(files)
	}
	for i, f := range slices.Backward(files) {
		if r.action == target && f.Version <= r.version {
			break
		}
		if !f.Applied {
			continue
		}
		if f.Path == "" {
			return nil, nil, fmt.Errorf("missing migration file for applied version %d", f.Version)
		}
		changes = append(changes, change{file: f, down: true})
		if r.action == redo {
			files[i].Applied = false
		}
		if len(changes) == r.steps {
			break
		}
	}
	return files, changes, nil
}

// A redo may turn once, from rollback to forward migration.
func checkOrder(changes []change) {
	for i := 1; i < len(changes); i++ {
		prev, step := changes[i-1], changes[i]
		if step.down {
			assert.That(prev.down && step.file.Version < prev.file.Version, "migrate: rollback order")
		} else if !prev.down {
			assert.That(step.file.Version > prev.file.Version, "migrate: forward order")
		}
	}
}
