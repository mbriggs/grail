package jobrun

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/wirejson"
)

var (
	ErrInvalidStep = errors.New("job: invalid continuation step")
	ErrResumeLimit = errors.New("job: resumption limit reached")
	ErrYield       = errors.New("job: resume requested")
)

type StepsKey struct{}
type ExecutionKey struct{}

type Progress struct {
	Completed []string       `json:"completed,omitempty"`
	Current   string         `json:"current,omitempty"`
	Cursor    jsontext.Value `json:"cursor,omitzero"`
}

// Steps lives for one handler invocation. Only Progress survives a pause.
type Steps struct {
	Stopped error
	Seen    map[string]bool
	Reason  string
	Progress
	Transactional, ResumePending         bool
	Running, Advanced, Isolating, Closed bool
}

func LoadSteps(data []byte) (*Steps, error) {
	c := &Steps{Seen: make(map[string]bool)}
	if err := Decode(data, &c.Progress); err != nil {
		return nil, err
	}
	if c.Current == "" && len(c.Cursor) != 0 {
		return nil, fmt.Errorf("%w: cursor without step", ErrInvalidPayload)
	}
	return c, nil
}

type Resume struct {
	Wait                 func(int, error) time.Duration
	Priority             *int32
	Queue                string
	MaxResumptions       int
	DisableResumeOnError bool
}

// outranksResume reports errors that settle the job themselves, but shouldn't lose its progress.
func outranksResume(err error) bool {
	_, waits := Deferral(err)
	return waits || errors.Is(err, ErrOutcomeUnknown)
}

// Resolve returns a checkpoint only for an intentional pause or advanced
// external work. A transactional error must roll back the entire page.
func (p Resume) Resolve(c *Steps, resumptions int, err error) (Decision, error) {
	var d Decision
	if err == nil {
		err = c.Stopped
	}
	if err == nil {
		if c.Current != "" || len(c.Seen) < len(c.Completed) {
			return d, fmt.Errorf("%w: missing previously recorded steps", ErrInvalidStep)
		}
		return d, nil
	}
	if outranksResume(err) {
		return c.keep(err)
	}
	if errtree.Only(err, ErrYield) {
		if !errtree.Only(c.Stopped, ErrYield) {
			return d, ErrInvalidStep
		}
		err = nil
	} else if c.Transactional || p.DisableResumeOnError || !c.Advanced || errors.Is(err, ErrInvalidStep) || errors.Is(err, ErrInvalidPayload) || errors.Is(err, ErrSerialization) {
		return d, err
	}
	return p.schedule(c, resumptions, err)
}

// keep saves the progress of a job that fails or waits now, whatever the policy says about
// errors. Its next run goes on from here.
func (c *Steps) keep(err error) (Decision, error) {
	if c.Transactional || !c.Advanced {
		return Decision{}, err
	}
	raw, encodeErr := json.Marshal(c.Progress, wirejson.Stored())
	if encodeErr != nil {
		return Decision{}, errors.Join(err, fmt.Errorf("%w: %w", ErrSerialization, encodeErr))
	}
	return Decision{Kept: raw}, err
}

func (p Resume) schedule(c *Steps, resumptions int, err error) (Decision, error) {
	var d Decision
	if p.MaxResumptions > 0 && resumptions >= p.MaxResumptions {
		if err == nil {
			return d, ErrResumeLimit
		}
		return d, errors.Join(ErrResumeLimit, err)
	}
	delay := 5 * time.Second
	if p.Wait != nil {
		delay = p.Wait(resumptions+1, err)
	}
	if delay < 0 {
		return d, fmt.Errorf("%w: negative resume delay", ErrInvalidStep)
	}
	raw, encodeErr := json.Marshal(c.Progress, wirejson.Stored())
	if encodeErr != nil {
		return d, fmt.Errorf("%w: %w", ErrSerialization, encodeErr)
	}
	return Decision{Progress: raw, Wait: delay, Priority: p.Priority, Queue: p.Queue, Cause: err}, nil
}
