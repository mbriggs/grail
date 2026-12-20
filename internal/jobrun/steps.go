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
	Cursor    jsontext.Value `json:"cursor,omitempty"`
}

// Steps lives for one handler invocation. Only Progress survives a pause.
type Steps struct {
	Progress
	Transactional, ResumePending         bool
	Reason                               string
	Seen                                 map[string]bool
	Running, Advanced, Isolating, Closed bool
	Stopped                              error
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
	MaxResumptions       int
	DisableResumeOnError bool
	Wait                 func(int, error) time.Duration
	Queue                string
	Priority             *int32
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
	yield := func(e error) bool { return e == ErrYield }
	if errtree.Single(err, yield) {
		if !errtree.Single(c.Stopped, yield) {
			return d, ErrInvalidStep
		}
		err = nil
	} else if c.Transactional || p.DisableResumeOnError || !c.Advanced || errors.Is(err, ErrInvalidStep) || errors.Is(err, ErrInvalidPayload) || errors.Is(err, ErrSerialization) {
		return d, err
	}
	return p.schedule(c, resumptions, err)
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
