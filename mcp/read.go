package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mbriggs/grail/record"
)

// Read is a tool that answers a question about no one record, such as what needs
// attention today. Use a Resource for records, since find, get and wait cover those.
//
// Its answer writes a JSON object. If it names records of a Resource, check that the
// caller has that one's scope.
type Read[C Caller, A any] struct {
	Tool, Description, Scope string
	// Refuse says why a caller can't use it whatever they allowed, or nothing if they can.
	Refuse func(C) string
	// Outside says that it asks another system.
	Outside bool
	Run     func(ctx context.Context, db record.DB, who C, args A) (any, error)
}

func (r Read[C, A]) addTo(s *Server[C]) error {
	if r.Tool == "" || r.Description == "" || r.Scope == "" || r.Run == nil {
		return fmt.Errorf("read %q needs a Tool, a Description, a Scope and Run", r.Tool)
	}
	input, err := schemaFor[A]()
	if err != nil {
		return fmt.Errorf("read %q: %w", r.Tool, err)
	}
	if input.Type != "object" || input.Closed == nil {
		return fmt.Errorf("read %q: its arguments must be a struct", r.Tool)
	}
	return s.declare(&declared[C]{scope: r.Scope, refuse: r.Refuse, tool: tool[C]{Name: r.Tool, Description: r.Description, Input: input, Reads: true, Idempotent: true, Outside: r.Outside,
		run: func(ctx context.Context, who C, in sent) (any, error) {
			args, err := into[A](in.args)
			if err != nil {
				return nil, err
			}
			return r.Run(ctx, s.settings.DB, who, args)
		}}})
}

// declare adds a tool of the application's, whose name must be free.
func (s *Server[C]) declare(d *declared[C]) error {
	if s.declared[d.Name] != nil || slices.Contains([]string{"find", "get", "wait"}, d.Name) {
		return fmt.Errorf("there are two tools named %q", d.Name)
	}
	s.declared[d.Name] = d
	s.own = append(s.own, d)
	return nil
}

// Image is a picture for the agent to look at. Type is as in image/webp.
type Image struct {
	Type string
	Data []byte
}

// maxImages bounds the bytes of the images in one answer. Agents pay for each.
const maxImages = 4 << 20

type illustrated struct {
	facts  any
	images []Image
}

// WithImages adds images to the answer of a Read. Together they can hold 4 MiB.
func WithImages(facts any, images ...Image) any { return illustrated{facts, images} }

func (i illustrated) check() error {
	size := 0
	for _, image := range i.images {
		size += len(image.Data)
	}
	if size > maxImages {
		return errors.New("mcp: the images of an answer are over 4 MiB; make them smaller")
	}
	return nil
}
