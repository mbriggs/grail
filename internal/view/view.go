// Package view compiles a small HTML-first view language for application trials.
package view

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"reflect"
	"strings"
	"sync"
	"text/template/parse"

	helpers "github.com/mbriggs/grail/helper"
)

// Template retains no request state and may be reused concurrently.
type Template struct {
	data, receiver reflect.Type
	html           *template.Template
}

type frame struct {
	Data, View any
	Args       []any
	Probe      bool
}

func (t *Template) Render(data, receiver any) (template.HTML, error) {
	if reflect.TypeOf(data) != t.data || reflect.TypeOf(receiver) != t.receiver {
		return "", fmt.Errorf("view %s: expected data %v and receiver %v", t.html.Name(), t.data, t.receiver)
	}
	return capture(t.html, frame{Data: data, View: receiver})
}

type executable interface{ Execute(io.Writer, any) error }

// A renderedBuffer collects output from html/template or existing HTML
// sections. Text layouts must use String so their output stays plain text.
type renderedBuffer struct{ strings.Builder }

func (b *renderedBuffer) html() template.HTML {
	// #nosec G203 -- Call only on successfully rendered HTML, never on template source.
	return template.HTML(b.String())
}

func capture(t executable, f frame) (template.HTML, error) {
	b := captures.Get().(*bytes.Buffer)
	defer captures.Put(b)
	b.Reset()
	if err := t.Execute(b, f); err != nil {
		return "", err
	}
	// #nosec G203 -- The template succeeded, so this is its escaped output.
	return template.HTML(b.String()), nil
}

// captures keep the memory that a block's content grew into for the next block.
var captures = sync.Pool{New: func() any { return new(bytes.Buffer) }}

var htmlType = reflect.TypeFor[template.HTML]()
var errorType = reflect.TypeFor[error]()

func returnsHTML(t reflect.Type) bool {
	return t.NumOut() == 2 && t.Out(0) == htmlType && t.Out(1) == errorType
}

var errLifetime = errors.New("view: yield must run synchronously during its helper")

// One callback belongs to one helper invocation. Never hold the lock while
// running template code. A recursive yield must fail instead of deadlocking.
type callback struct {
	failure error
	body    *template.Template
	drained chan struct{}
	locals  []any
	outer   frame
	// component names the yielded type when it has slots.
	component string
	mu        sync.Mutex
	running   bool
}

func (b *callback) call(values []reflect.Value) (html template.HTML, err error) {
	b.mu.Lock()
	if b.running {
		b.failure = errLifetime
	}
	if b.failure != nil {
		err = b.failure
		b.mu.Unlock()
		return "", err
	}
	b.running = true
	body, f, locals, component := b.body, b.outer, b.locals, b.component
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.running = false
		if b.failure == nil {
			b.failure = err
		}
		if b.failure != nil {
			html, err = "", b.failure
		}
		if b.drained != nil {
			close(b.drained)
		}
	}()
	args := make([]any, len(f.Args)+len(locals)+len(values))
	n := copy(args, f.Args)
	n += copy(args[n:], locals)
	for i, v := range values {
		args[n+i] = v.Interface()
	}
	f.Args = args
	html, err = capture(body, f)
	if err == nil && component != "" && !helpers.Blank(html) {
		return "", fmt.Errorf("%s: %s has content outside its slots: %q", body.Name(), component, strings.Trim(string(html), " \t\r\n\f"))
	}
	return html, err
}

// Detach the request even when a helper panics. If it returned during
// a yield, keep the request alive until that body stops using it.
func (b *callback) finish() error {
	b.mu.Lock()
	b.body, b.outer, b.locals = nil, frame{}, nil
	if b.running {
		b.failure = errLifetime
		b.drained = make(chan struct{})
	}
	failure, drained := b.failure, b.drained
	b.failure = errLifetime // All later calls fail without accessing the request.
	b.mu.Unlock()
	if drained != nil {
		<-drained
	}
	return failure
}

func bind(body *template.Template, method reflect.Method, captures int, build builder, component string) blockFunc {
	sig := method.Type.In(method.Type.NumIn() - 1)
	return func(outer frame, receiver any, args ...any) (html template.HTML, err error) {
		b := callback{component: component, body: body, outer: outer, locals: args[:captures]}
		args = args[captures:]
		defer func() {
			if failure := b.finish(); failure != nil {
				html, err = "", failure
			}
		}()
		yield := reflect.MakeFunc(sig, func(values []reflect.Value) []reflect.Value {
			result, failure := b.call(values)
			if failure != nil {
				return []reflect.Value{reflect.ValueOf(result), reflect.ValueOf(failure)}
			}
			return []reflect.Value{reflect.ValueOf(result), reflect.Zero(errorType)}
		})
		given, err := build(args)
		if err != nil {
			return "", err
		}
		in := append([]reflect.Value{reflect.ValueOf(receiver)}, given...)
		result := method.Func.Call(append(in, yield))
		if !result[1].IsNil() {
			return "", result[1].Interface().(error)
		}
		return result[0].Interface().(template.HTML), nil
	}
}

var errStop = errors.New("view validation")

const validationPrefix = "{{if .Probe}}{{stop}}{{end}}"

// Execute triggers html/template's contextual escape pass before any
// application code runs. The probe aborts at the start of the template.
func prepare(name, src string, funcs template.FuncMap, blocks map[string]string) (*template.Template, error) {
	funcs["stop"] = func() (string, error) { return "", errStop }
	t, err := template.New(name).Funcs(funcs).Parse(validationPrefix + src)
	if err != nil {
		return nil, err
	}
	if err = t.Execute(io.Discard, frame{Probe: true}); !errors.Is(err, errStop) {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	checkBlocks(t.Tree.Root, blocks)
	for _, loc := range blocks {
		return nil, fmt.Errorf("%s: block requires HTML element content", loc)
	}
	return t, nil
}

// html/template appends an escaper to each output pipeline. Fail closed
// if Go changes its internal spelling or removes a call inside a comment.
func checkBlocks(list *parse.ListNode, blocks map[string]string) {
	if list == nil {
		return
	}
	for _, node := range list.Nodes {
		switch n := node.(type) {
		case *parse.RangeNode:
			checkBlocks(n.List, blocks)
			checkBlocks(n.ElseList, blocks)
		case *parse.IfNode:
			checkBlocks(n.List, blocks)
			checkBlocks(n.ElseList, blocks)
		case *parse.ActionNode:
			cmds := n.Pipe.Cmds
			if len(cmds) == 2 && cmds[1].String() == "_html_template_htmlescaper" {
				delete(blocks, cmds[0].Args[0].String())
			}
		}
	}
}
