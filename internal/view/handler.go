package view

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// Handler translates trusted templates to Grail source during loading.
// Suffix includes both format and handler, for example ".html.card".
// Translate receives the physical path and source. Preserve line breaks
// for diagnostics. Never interpolate request data into generated source.
type Handler struct {
	Suffix    string
	Translate func(path, source string) (string, error)
}

func (Handler) binding()           {}
func (Entry[C, D]) binding()       {}
func (Text[C, D]) binding()        {}
func (TurboStream[C, D]) binding() {}

type entryBinding interface {
	Binding
	key() key
}

var handlerSuffix = regexp.MustCompile(`^\.(html|text)\.[a-z][a-z0-9_]*$`)

func (s *Set) register(h Handler) error {
	if !handlerSuffix.MatchString(h.Suffix) || strings.HasSuffix(h.Suffix, ".grail") || h.Translate == nil {
		return fmt.Errorf("invalid view handler %q", h.Suffix)
	}
	for _, prior := range s.handlers {
		if prior.Suffix == h.Suffix {
			return fmt.Errorf("duplicate view handler %q", h.Suffix)
		}
	}
	s.handlers = append(s.handlers, h)
	return nil
}

type readView func(name string) (path, text string, err error)

// Cache the original bytes for development checks. Only translate once
// per physical file, even when multiple receivers bind the same partial.
func (s *Set) reader(files fs.FS, sources map[string]source) readView {
	translated := make(map[string]string)
	read := func(name string) source {
		if src, ok := sources[name]; ok {
			return src
		}
		b, err := fs.ReadFile(files, name)
		src := source{text: string(b), err: err}
		sources[name] = src
		return src
	}
	return func(name string) (string, string, error) {
		src := read(name)
		if !errors.Is(src.err, fs.ErrNotExist) {
			return name, src.text, src.err
		}
		base := strings.TrimSuffix(name, ".grail")
		for _, h := range s.handlers {
			format, _, _ := strings.Cut(h.Suffix[1:], ".")
			stem, ok := strings.CutSuffix(base, "."+format)
			if !ok {
				continue
			}
			path := stem + h.Suffix
			alt := read(path)
			if errors.Is(alt.err, fs.ErrNotExist) {
				continue
			}
			if alt.err != nil {
				return path, "", alt.err
			}
			if text, ok := translated[path]; ok {
				return path, text, nil
			}
			text, err := h.Translate(path, alt.text)
			// A translator may return fs.ErrNotExist for a missing dependency.
			// A conventional layout must never treat that as an absent template.
			if err != nil {
				return path, "", errors.New(path + ": " + err.Error())
			}
			translated[path] = text
			return path, text, nil
		}
		return name, "", src.err
	}
}
