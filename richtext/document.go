package richtext

import (
	"errors"
	"fmt"
	"html/template"
	"iter"
	"slices"
)

// slotIDs preserves slot order and repetitions. A verifier runs at most
// once per token, including tokens rejected with an error or empty ID.
type slotIDs []string
type verifiedTokens map[string]string

func (ids slotIDs) bind(i int, token string, verify func(string) (string, error), checked verifiedTokens) bool {
	id, ok := checked[token]
	if !ok && token != "" {
		var err error
		id, err = verify(token)
		if err != nil {
			id = ""
		}
		checked[token] = id
	}
	ids[i] = id
	return id != ""
}

// Document pins each verified ID to its slot in an immutable source.
// Visibility belongs to the caller and can change between renders.
type Document struct {
	missing  func(string) string
	plain    func(id, label string) string
	ordinary Content
	source   string
	ids      slotIDs
	rules    rules
}

func (Document) String() string     { return "richtext.Document[redacted]" }
func (d Document) GoString() string { return d.String() }

// Scan accepts action-text-attachment tags and Trix figures with a signed
// sgid in data-trix-attachment. It discards submitted presentation details
// and verifies attachment signatures without granting access to their
// targets. Pass a local verifier. Any verification error rejects that slot.
// Bound input size before scanning. The document retains sanitized
// markup when it contains references.
func Scan(source string, verify func(string) (string, error)) (Document, error) {
	return LinkPolicy{}.Scan(source, verify)
}

// Scan applies this link policy to the document and all its renders.
func (p LinkPolicy) Scan(source string, verify func(string) (string, error)) (Document, error) {
	docs, err := p.ScanMany([]string{source}, verify)
	if err != nil {
		return Document{}, err
	}
	return docs[0], nil
}

// ScanError identifies a document that could not be parsed in a batch.
// Invalid signatures still produce missing references.
type ScanError struct {
	Err   error
	Index int // Zero-based position in the supplied sources.
}

func (e *ScanError) Error() string { return fmt.Sprintf("richtext: sources[%d]: %v", e.Index, e.Err) }
func (e *ScanError) Unwrap() error { return e.Err }

// ScanMany shares signature work only within one batch. Supply the
// purpose-bound verifier's Verify method. Reject a malformed page as a unit.
// A document parse failure returns a *ScanError and no documents.
func ScanMany(sources []string, verify func(string) (string, error)) ([]Document, error) {
	return LinkPolicy{}.ScanMany(sources, verify)
}

// ScanMany applies this link policy to the document and all its renders.
func (p LinkPolicy) ScanMany(sources []string, verify func(string) (string, error)) ([]Document, error) {
	docs := make([]Document, 0, len(sources))
	for doc, err := range p.ScanEach(sources, verify) {
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// ScanEach yields one document per source, sharing verification only within
// this iteration. A parse failure yields a zero Document and a *ScanError.
// Continue to read later documents or break to stop verification. A nil
// verifier yields one configuration error and stops before reading sources.
func (p LinkPolicy) ScanEach(sources []string, verify func(string) (string, error)) iter.Seq2[Document, error] {
	return func(yield func(Document, error) bool) {
		if verify == nil {
			yield(Document{}, errors.New("richtext: missing reference verifier"))
			return
		}
		verified := make(verifiedTokens)
		for i, source := range sources {
			if !yield(p.scanDocument(i, source, verify, verified)) {
				return
			}
		}
	}
}

func (p LinkPolicy) scanDocument(i int, source string, verify func(string) (string, error), verified verifiedTokens) (Document, error) {
	// HTML5 repair can move slots. Bind identities in the final tree's
	// order and never replay the verifier while repairing the markup.
	var tokens []string
	out, err := canonical(source, func(s string) (Content, error) {
		tokens = tokens[:0]
		return p.parse(s, func(token string, _ Inline) (slot, error) {
			tokens = append(tokens, token)
			return slot{retain: true}, nil
		})
	})
	if err != nil {
		return Document{}, &ScanError{Index: i, Err: err}
	}
	if len(tokens) == 0 {
		return Document{rules: rules{links: p}, ordinary: out}, nil
	}
	d := Document{rules: rules{links: p}, source: string(out.HTML)}
	d.ids = make(slotIDs, len(tokens))
	for j, token := range tokens {
		d.ids.bind(j, token, verify, verified)
	}
	return d, nil
}

// References preserves repetitions and leaves an empty ID at rejected slots.
func (d Document) References() []string { return slices.Clone(d.ids) }

// WithMissing selects fallback text by verified ID when a reference is
// unavailable. Invalid signatures still use the render call's fallback.
// The callback must be safe for concurrent renders. Its result is escaped.
func (d Document) WithMissing(text func(id string) string) Document {
	d.missing = text
	return d
}

// WithPlainText customizes the text of visible attachments for Display
// and Editor. For example, a preview that repeats an adjacent link can
// return an empty string. HTML, missing labels and Stored are unchanged.
// The function must be safe for concurrent renders.
func (d Document) WithPlainText(text func(id, label string) string) Document {
	d.plain = text
	return d
}

// Display escapes each visible label. Invalid, missing and empty labels
// use the escaped fallback. Neither path emits a signed token.
func (d Document) Display(labels map[string]string, fallback string) (Content, error) {
	return d.DisplayWith(labels, fallback, nil)
}

// Inline describes one visible reference in the sanitized document.
// A repeated ID can appear in different contexts. InCode includes pre.
type Inline struct {
	ID, Label      string
	InLink, InCode bool
}

// DisplayWith calls render only for visible slots. An empty fragment
// uses the escaped label. The label supplies plain text by default.
// Return only trusted inline HTML. A render error discards all output.
func (d Document) DisplayWith(labels map[string]string, fallback string, render func(Inline) (template.HTML, error)) (Content, error) {
	return d.render(labels, fallback, func(ref Inline) (slot, error) {
		if render == nil {
			return slot{label: ref.Label}, nil
		}
		html, err := render(ref)
		return slot{label: ref.Label, fragment: html}, err
	})
}

// Editor includes a verified token only for a visible label. Authorize
// the editor first and check submitted tokens again on every write.
func (d Document) Editor(labels map[string]string, fallback string) (Content, error) {
	return d.EditorWith(labels, fallback, nil)
}

// EditorWith rebuilds Action Text content-type and content attributes for
// editors such as Lexxy. Only visible references reach render. Supply a
// trusted inline fragment and an application-selected content type.
// Client-supplied attributes are discarded on the next Scan.
func (d Document) EditorWith(labels map[string]string, fallback string, render func(id, label string) (string, template.HTML, error)) (Content, error) {
	return d.render(labels, fallback, func(ref Inline) (slot, error) {
		s := slot{label: ref.Label, retain: true}
		if render == nil {
			return s, nil
		}
		kind, content, err := render(ref.ID, ref.Label)
		s.kind, s.content = kind, content
		return s, err
	})
}

// Stored preserves authorized tokens for persistence. Never send this
// markup directly to readers. It derives search text from the saved markup. Removing a node can
// join text on either side and change where Action Text trims newlines.
// Only authorized slots survive into this pass. Keep their labels out of
// both columns and let the application choose a searchable placeholder.
func (d Document) Stored(labels map[string]string, fallback, placeholder string) (markup, text string, err error) {
	out, err := d.render(labels, fallback, func(Inline) (slot, error) { return slot{retain: true}, nil })
	if err != nil {
		return "", "", err
	}
	markup = string(out.HTML)
	if len(d.ids) == 0 {
		return markup, out.Text, nil
	}
	index, err := canonical(markup, func(s string) (Content, error) {
		return d.rules.parse(s, func(string, Inline) (slot, error) {
			return slot{retain: true, index: placeholder, hasIndex: true}, nil
		})
	})
	if err != nil {
		return "", "", err
	}
	return string(index.HTML), index.Text, nil
}

func (d Document) render(labels map[string]string, fallback string, render func(Inline) (slot, error)) (Content, error) {
	if len(d.ids) == 0 {
		return d.ordinary, nil
	}
	i := 0
	return d.rules.parse(d.source, func(_ string, ref Inline) (slot, error) {
		id := d.ids[i]
		i++
		label := labels[id]
		if id == "" || label == "" {
			if id != "" && d.missing != nil {
				return slot{label: d.missing(id)}, nil
			}
			return slot{label: fallback}, nil
		}
		ref.ID, ref.Label = id, label
		value, err := render(ref)
		if err == nil && d.plain != nil && value.label != "" {
			value.index = d.plain(id, label)
			value.hasIndex = true
		}
		return value, err
	})
}
