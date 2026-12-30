package helper

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Tokens is a list of names such as classes: text, a list, or a group whose
// true entries are kept, as in class: ["btn", {active: data.Current}].
type Tokens any

// Attrs are the HTML attributes every tag helper accepts. Put a less common one
// in Other, as in attrs: {popovertarget: "menu"}. Data and aria names use
// underscores or dashes. Data values other than text are written as JSON.
type Attrs struct {
	Class        Tokens
	TabIndex     *int `option:"tabindex"`
	Data, Aria   map[string]any
	Other        map[string]any `option:"attrs"`
	ID           string         `option:"id"`
	Title        string
	Role         string
	Rel          string
	Target       string
	Style        string
	Lang         string
	Dir          string
	Placeholder  string
	Autocomplete string
	Hidden       bool
	Disabled     bool
	Required     bool
	Readonly     bool `option:"readonly"`
	Autofocus    bool
}

// WithDefaults adds a component's own attributes to the ones its caller gave.
// Classes join, with the component's first. For any other attribute the caller's
// value wins, whichever option set it. A zero field counts as missing, so a caller
// turns off a default with attrs: {disabled: false}. Neither value is modified.
func (a Attrs) WithDefaults(defaults Attrs) Attrs {
	given := a.names()
	out, own := reflect.ValueOf(&a).Elem(), reflect.ValueOf(defaults)
	for i, name := range simpleAttributes {
		if name != "" && !given[name] {
			out.Field(i).Set(own.Field(i))
		}
	}
	if a.TabIndex != nil {
		index := *a.TabIndex
		a.TabIndex = &index
	}
	a.Class, a.Other = a.classes()
	defaults.Class, defaults.Other = defaults.classes()
	a.Class = []any{defaults.Class, a.Class}
	a.Data = missing(given, "data-", a.Data, defaults.Data)
	a.Aria = missing(given, "aria-", a.Aria, defaults.Aria)
	a.Other = missing(given, "", a.Other, defaults.Other)
	return a
}

// classes moves a class given in attrs: to its own option, so that it can join.
// Giving both is still a duplicate, which the element reports.
func (a Attrs) classes() (Tokens, map[string]any) {
	if a.Class != nil {
		return a.Class, a.Other
	}
	rest := maps.Clone(a.Other)
	maps.DeleteFunc(rest, func(key string, _ any) bool { return strings.EqualFold(key, "class") })
	if len(a.Other)-len(rest) != 1 {
		return nil, a.Other
	}
	for key, value := range a.Other {
		if _, kept := rest[key]; kept {
			continue
		}
		if _, isBool := present(value).(bool); !isBool { // As elsewhere in attrs:, false writes nothing.
			return value, rest
		}
	}
	return nil, rest
}

// simpleAttribute names the attribute a field sets, or returns nothing for the
// fields that hold classes or a group of attributes.
func simpleAttribute(field reflect.StructField) string {
	switch field.Name {
	case "Class", "Data", "Aria", "Other":
		return ""
	}
	return strings.ToLower(field.Name)
}

// simpleAttributes has that name for each field of Attrs, in order.
var simpleAttributes = func() []string {
	var names []string
	for field := range reflect.TypeFor[Attrs]().Fields() {
		names = append(names, simpleAttribute(field))
	}
	return names
}()

// names lists the attributes that a sets, spelled as they are written.
func (a Attrs) names() map[string]bool {
	names := map[string]bool{}
	fields := reflect.ValueOf(a)
	for i, name := range simpleAttributes {
		if name != "" && !fields.Field(i).IsZero() {
			names[name] = true
		}
	}
	for prefix, group := range map[string]map[string]any{"data-": a.Data, "aria-": a.Aria, "": a.Other} {
		for key := range group {
			names[written(prefix, key)] = true
		}
	}
	return names
}

func written(prefix, key string) string {
	if prefix != "" {
		key = prefix + strings.ReplaceAll(key, "_", "-")
	}
	return strings.ToLower(key)
}

// missing returns a new group, so neither input is shared with the result.
func missing(given map[string]bool, prefix string, group, defaults map[string]any) map[string]any {
	out := make(map[string]any, len(group)+len(defaults))
	maps.Copy(out, group)
	for key, value := range defaults {
		if !given[written(prefix, key)] {
			out[key] = value
		}
	}
	return out
}

// validName is a small letter or one of first, then also digits and the rest. Every tag checks its
// names, and a regular expression takes several times as long.
func validName(name, first, rest string) bool {
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', strings.IndexByte(first, c) >= 0:
		case i > 0 && (c >= '0' && c <= '9' || strings.IndexByte(rest, c) >= 0):
		default:
			return false
		}
	}
	return name != ""
}

// These accept a URL or code. A helper that needs one checks its value.
var reservedAttributes = []string{"href", "src", "srcset", "srcdoc", "action", "formaction", "xlink:href", "ping", "poster", "background", "cite", "data", "codebase", "http-equiv"}

// CheckAttribute rejects an attribute name that attrs: cannot set. Templates
// check literal names with it when they load.
func CheckAttribute(name string) error {
	lower := strings.ToLower(name)
	if !validName(name, "_ABCDEFGHIJKLMNOPQRSTUVWXYZ", ".:-") || lower == "data-" || lower == "aria-" || strings.HasPrefix(lower, "on") || slices.Contains(reservedAttributes, lower) {
		return fmt.Errorf("helper: attribute %q is not allowed here", name)
	}
	return nil
}

type tag struct {
	seen []string // A tag has few attributes, so a search is faster than a map.
	err  error
	out  strings.Builder
}

func openTag(name string, a Attrs, own ...string) *tag {
	t := &tag{seen: make([]string, 0, 8)}
	t.out.WriteString("<" + name)
	// A helper's own attributes win. Pairs come first so a caller cannot repeat one.
	for i := 0; i+1 < len(own); i += 2 {
		t.set(own[i], own[i+1])
	}
	t.attrs(a)
	return t
}

func (t *tag) fail(err error) {
	if t.err == nil {
		t.err = err
	}
}

func (t *tag) set(name, value string) {
	key := strings.ToLower(name)
	if slices.Contains(t.seen, key) {
		t.fail(fmt.Errorf("helper: duplicate attribute %q", name))
		return
	}
	t.seen = append(t.seen, key)
	for _, part := range [...]string{" ", name, `="`, escape(value), `"`} {
		t.out.WriteString(part)
	}
}

func (t *tag) attrs(a Attrs) {
	classes, err := tokens(a.Class)
	if err != nil {
		t.fail(fmt.Errorf("helper: attribute %q: %w", "class", err))
	}
	for _, pair := range [][2]string{
		{"id", a.ID}, {"class", strings.Join(classes, " ")}, {"title", a.Title}, {"role", a.Role}, {"rel", a.Rel}, {"target", a.Target},
		{"style", a.Style}, {"lang", a.Lang}, {"dir", a.Dir}, {"placeholder", a.Placeholder}, {"autocomplete", a.Autocomplete},
	} {
		if pair[1] != "" {
			t.set(pair[0], pair[1])
		}
	}
	if a.TabIndex != nil {
		t.set("tabindex", strconv.Itoa(*a.TabIndex))
	}
	for _, flag := range []struct {
		name string
		on   bool
	}{{"hidden", a.Hidden}, {"disabled", a.Disabled}, {"required", a.Required}, {"readonly", a.Readonly}, {"autofocus", a.Autofocus}} {
		if flag.on {
			t.set(flag.name, flag.name)
		}
	}
	t.group("data-", a.Data, dataValue)
	t.group("aria-", a.Aria, ariaValue)
	t.group("", a.Other, plainValue)
}

func (t *tag) group(prefix string, values map[string]any, format func(any) (string, bool, error)) {
	for _, key := range slices.Sorted(maps.Keys(values)) {
		name := key
		if prefix != "" {
			name = prefix + strings.ReplaceAll(key, "_", "-")
		}
		if err := CheckAttribute(name); err != nil {
			t.fail(err)
			return
		}
		value, ok, err := format(present(values[key]))
		if err != nil {
			t.fail(fmt.Errorf("helper: attribute %q: %w", name, err))
			return
		}
		// Turbo asks an empty question, so a blank one means don't ask.
		if ok && (value != "" || !strings.EqualFold(name, "data-turbo-confirm")) {
			t.set(name, value)
		}
	}
}

// body must already be escaped.
func (t *tag) wrap(name, body string) (template.HTML, error) {
	if t.err != nil {
		return "", t.err
	}
	t.out.Grow(len(body) + len(name) + len("></>"))
	for _, part := range [...]string{">", body, "</", name, ">"} {
		t.out.WriteString(part)
	}
	return trusted(t.out.String()), nil
}

// scalar accepts text and numbers, including an application's own named types.
func scalar(v any) (string, bool) {
	if s, ok := v.(fmt.Stringer); ok {
		return s.String(), true
	}
	rv := reflect.ValueOf(v)
	switch k := rv.Kind(); {
	case k == reflect.String:
		return rv.String(), true
	case k >= reflect.Int && k <= reflect.Float64 && k != reflect.Uintptr:
		return fmt.Sprint(v), true
	}
	return "", false
}

// Stimulus reads numbers, booleans and objects from data attributes as JSON.
func dataValue(v any) (string, bool, error) {
	if v == nil {
		return "", false, nil
	}
	if s, ok := scalar(v); ok {
		return s, true, nil
	}
	encoded, err := json.Marshal(v, json.Deterministic(true))
	return string(encoded), true, err
}

// false is meaningful to assistive technology, so it stays in the output.
func ariaValue(v any) (string, bool, error) {
	switch v := v.(type) {
	case nil:
		return "", false, nil
	case bool:
		return strconv.FormatBool(v), true, nil
	case []any, map[string]any, []string:
		list, err := tokens(v)
		return strings.Join(list, " "), len(list) > 0, err
	}
	if s, ok := scalar(v); ok {
		return s, true, nil
	}
	return "", false, fmt.Errorf("unsupported value %T", v)
}

func plainValue(v any) (string, bool, error) {
	switch v := v.(type) {
	case nil:
		return "", false, nil
	case bool:
		return "", v, nil
	}
	if s, ok := scalar(v); ok {
		return s, true, nil
	}
	return "", false, fmt.Errorf("unsupported value %T", v)
}

type tokenList []string

func tokens(v Tokens) ([]string, error) {
	var out tokenList
	err := out.visit(v)
	return out, err
}

func (l *tokenList) add(text string) {
	for name := range strings.FieldsSeq(text) {
		if !slices.Contains(*l, name) {
			*l = append(*l, name)
		}
	}
}

func (l *tokenList) visit(v any) error {
	switch v := present(v).(type) {
	case nil:
	case []string:
		for _, name := range v {
			l.add(name)
		}
	case []any:
		for _, item := range v {
			if err := l.visit(item); err != nil {
				return err
			}
		}
	case map[string]bool:
		conditions := make(map[string]any, len(v))
		for name, on := range v {
			conditions[name] = on
		}
		return l.conditions(conditions)
	case map[string]any:
		return l.conditions(v)
	default:
		text, ok := scalar(v)
		if !ok {
			return errors.New("expected names, a list or a group of conditions")
		}
		l.add(text)
	}
	return nil
}

func (l *tokenList) conditions(v map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(v)) {
		on, ok := v[name].(bool)
		if !ok {
			return fmt.Errorf("%q needs true or false, got %T", name, v[name])
		}
		if on {
			l.add(name)
		}
	}
	return nil
}

// ClassNames joins names and drops repeats and false conditions.
func (Base) ClassNames(names ...Tokens) (string, error) {
	list := make([]any, len(names))
	for i, name := range names {
		list[i] = name
	}
	out, err := tokens(list)
	if err != nil {
		return "", fmt.Errorf("helper: %w", err)
	}
	return strings.Join(out, " "), nil
}
