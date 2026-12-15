// Package view compiles a small HTML-first view language for application trials.
package view

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"reflect"
	"strings"
	"text/template/parse"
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

func capture(t *template.Template, f frame) (template.HTML, error) {
	var b strings.Builder
	if err := t.Execute(&b, f); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

var htmlType = reflect.TypeFor[template.HTML]()
var errorType = reflect.TypeFor[error]()

func returnsHTML(t reflect.Type) bool {
	return t.NumOut() == 2 && t.Out(0) == htmlType && t.Out(1) == errorType
}

// The body is a synchronous lexical closure. Save its first failure even
// if the helper ignores the error or tries to yield again.
func bind(body *template.Template, method reflect.Method, captures int) any {
	sig := method.Type.In(method.Type.NumIn() - 1)
	return func(outer frame, receiver any, args ...any) (template.HTML, error) {
		locals := args[:captures]
		args = args[captures:]
		var failure error
		yield := reflect.MakeFunc(sig, func(values []reflect.Value) []reflect.Value {
			var result template.HTML
			if failure == nil {
				f := outer
				f.Args = make([]any, len(outer.Args)+captures+len(values))
				n := copy(f.Args, outer.Args)
				n += copy(f.Args[n:], locals)
				for i, v := range values {
					f.Args[n+i] = v.Interface()
				}
				result, failure = capture(body, f)
			}
			return []reflect.Value{reflect.ValueOf(result), reflect.ValueOf(&failure).Elem()}
		})
		in := make([]reflect.Value, len(args)+2)
		in[0] = reflect.ValueOf(receiver)
		for i, arg := range args {
			if arg == nil {
				in[i+1] = reflect.Zero(method.Type.In(i + 1))
			} else {
				in[i+1] = reflect.ValueOf(arg)
			}
		}
		in[len(in)-1] = yield
		result := method.Func.Call(in)
		if failure != nil {
			return "", failure
		}
		if !result[1].IsNil() {
			return "", result[1].Interface().(error)
		}
		return result[0].Interface().(template.HTML), nil
	}
}

var stop = errors.New("view validation")

// Execute triggers html/template's contextual escape pass before any
// application code runs. The probe aborts at the start of the template.
func prepare(name, src string, funcs template.FuncMap, blocks map[string]string) (*template.Template, error) {
	funcs["stop"] = func() (string, error) { return "", stop }
	t, err := template.New(name).Funcs(funcs).Parse("{{if .Probe}}{{stop}}{{end}}" + src)
	if err != nil {
		return nil, err
	}
	if err = t.Execute(io.Discard, frame{Probe: true}); !errors.Is(err, stop) {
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
