package mcp

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// schema is the part of JSON Schema that tools use. It comes from the struct that holds
// a tool's arguments:
//
//	Name string `json:"name" doc:"the new name" max:"100"`
//
// A field without omitempty is required. enum:"a,b" lists what it can be, and min and
// max bound a whole number, the characters of a string or the items of a list.
type schema struct {
	Type string `json:"type"`
	// Null takes null as well.
	Null        bool               `json:"-"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*schema `json:"properties,omitzero"`
	Required    []string           `json:"required,omitempty"`
	Closed      *bool              `json:"additionalProperties,omitempty"`
	Items       *schema            `json:"items,omitempty"`
	Enum        []string           `json:"enum,omitempty"`
	Pattern     string             `json:"pattern,omitempty"`
	Minimum     *int               `json:"minimum,omitempty"`
	Maximum     *int               `json:"maximum,omitempty"`
	MinLength   *int               `json:"minLength,omitempty"`
	MaxLength   *int               `json:"maxLength,omitempty"`
	MinItems    *int               `json:"minItems,omitempty"`
	MaxItems    *int               `json:"maxItems,omitempty"`
}

// MarshalJSON writes the type of one that takes null as a list.
func (s *schema) MarshalJSON() ([]byte, error) {
	type plain schema
	if !s.Null {
		return encode((*plain)(s))
	}
	return encode(struct {
		Type []string `json:"type"`
		*plain
	}{[]string{s.Type, "null"}, (*plain)(s)})
}

// Null is an argument that means something by null, which isn't the same as leaving it out.
type Null[T any] struct {
	// Sent says that it was given, and Value is nil for null.
	Sent  bool
	Value *T
}

// UnmarshalJSON reads null too.
func (n *Null[T]) UnmarshalJSON(raw []byte) error {
	n.Sent = true
	return json.Unmarshal(raw, &n.Value)
}

func (Null[T]) holds() reflect.Type { return reflect.TypeFor[T]() }

// Object is a JSON object of any shape, for the tool to check.
type Object = jsontext.Value

// schemaOf describes a type, or says why a tool can't take it.
func schemaOf(t reflect.Type) (*schema, error) {
	if t == reflect.TypeFor[Object]() {
		return &schema{Type: "object"}, nil
	}
	if null, ok := reflect.Zero(t).Interface().(interface{ holds() reflect.Type }); ok && t.Kind() == reflect.Struct {
		s, err := schemaOf(null.holds())
		if err == nil {
			s.Null = true
		}
		return s, err
	}
	switch t.Kind() { //nolint:exhaustive // The rest can't be described.
	case reflect.Pointer:
		return schemaOf(t.Elem())
	case reflect.String:
		return &schema{Type: "string"}, nil
	case reflect.Bool:
		return &schema{Type: "boolean"}, nil
	case reflect.Int32:
		return &schema{Type: "integer", Minimum: new(math.MinInt32), Maximum: new(math.MaxInt32)}, nil
	case reflect.Int, reflect.Int64:
		return &schema{Type: "integer"}, nil
	case reflect.Float64:
		return &schema{Type: "number"}, nil
	case reflect.Slice:
		items, err := schemaOf(t.Elem())
		return &schema{Type: "array", Items: items}, err
	case reflect.Struct:
		return structSchema(t)
	}
	return nil, fmt.Errorf("a tool can't take a %s", t)
}

func structSchema(t reflect.Type) (*schema, error) {
	s := &schema{Type: "object", Properties: map[string]*schema{}, Closed: new(false)}
	for field := range t.Fields() {
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			return nil, fmt.Errorf("%s.%s needs a name in JSON", t, field.Name)
		}
		property, err := describe(field)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t, field.Name, err)
		}
		s.Properties[name] = property
		if !strings.Contains(options, "omit") {
			s.Required = append(s.Required, name)
		}
	}
	return s, nil
}

func schemaFor[T any]() (*schema, error) { return schemaOf(reflect.TypeFor[T]()) }

func describe(field reflect.StructField) (*schema, error) {
	s, err := schemaOf(field.Type)
	if err != nil {
		return nil, err
	}
	s.Description = field.Tag.Get("doc")
	inner := s
	if s.Type == "array" {
		inner = s.Items
	}
	if enum := field.Tag.Get("enum"); enum != "" {
		if inner.Type != "string" {
			return nil, fmt.Errorf("enum is for strings, not %s", inner.Type)
		}
		inner.Enum = strings.Split(enum, ",")
	}
	var least, most *int
	if err := errors.Join(bound(field, "min", &least), bound(field, "max", &most)); err != nil {
		return nil, err
	}
	if err := s.limit(least, most); err != nil {
		return nil, err
	}
	return s, nil
}

// limit sets the least and most that a value can be, or hold.
func (s *schema) limit(least, most *int) error {
	switch s.Type {
	case "integer":
		if s.Minimum != nil && (least != nil && *least < *s.Minimum || most != nil && *most > *s.Maximum) {
			return errors.New("min and max are outside what its type holds")
		}
		s.Minimum, s.Maximum = cmp.Or(least, s.Minimum), cmp.Or(most, s.Maximum)
	case "string":
		s.MinLength, s.MaxLength = least, most
	case "array":
		s.MinItems, s.MaxItems = least, most
	default:
		if least != nil || most != nil {
			return fmt.Errorf("min and max don't fit a %s", s.Type)
		}
	}
	return nil
}

func bound(field reflect.StructField, tag string, to **int) error {
	text, ok := field.Tag.Lookup(tag)
	if !ok {
		return nil
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return fmt.Errorf("%s isn't a number", tag)
	}
	*to = &n
	return nil
}

// check says what is wrong with a value, and where, or returns nil.
func (s *schema) check(value any, at string) error {
	if value == nil && s.Null {
		return nil
	}
	switch s.Type {
	case "string":
		return s.checkString(value, at)
	case "integer":
		number, _ := value.(jsontext.Value)
		n, err := strconv.Atoi(number.String())
		if err != nil {
			return wrong(at, "must be a whole number")
		}
		return within(at, n, s.Minimum, s.Maximum, "")
	case "array":
		items, ok := value.([]any)
		if !ok {
			return wrong(at, "must be a list")
		}
		for i, item := range items {
			if err := s.Items.check(item, at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return within(at, len(items), s.MinItems, s.MaxItems, " items")
	case "object":
		fields, ok := value.(map[string]any)
		if !ok {
			return wrong(at, "must be an object")
		}
		return s.checkFields(fields, at)
	}
	return s.checkPlain(value, at)
}

func (s *schema) checkPlain(value any, at string) error {
	if _, ok := value.(bool); s.Type == "boolean" && !ok {
		return wrong(at, "must be true or false")
	}
	if s.Type != "number" {
		return nil
	}
	number, ok := value.(jsontext.Value)
	if !ok {
		return wrong(at, "must be a number")
	}
	if _, err := strconv.ParseFloat(number.String(), 64); err != nil {
		return wrong(at, "is too large")
	}
	return nil
}

func (s *schema) checkString(value any, at string) error {
	text, ok := value.(string)
	switch {
	case !ok:
		return wrong(at, "must be a string")
	case s.Enum != nil && !slices.Contains(s.Enum, text):
		return wrong(at, "must be one of %s", strings.Join(s.Enum, ", "))
	case s.Pattern != "" && !regexp.MustCompile(s.Pattern).MatchString(text):
		return wrong(at, "must match %s", s.Pattern)
	}
	return within(at, utf8.RuneCountInString(text), s.MinLength, s.MaxLength, " characters")
}

func wrong(at, format string, args ...any) error {
	where := cmp.Or(at, "/")
	return &Error{Code: InvalidParams, Message: strings.TrimSpace(strings.TrimPrefix(where, "/") + " " + fmt.Sprintf(format, args...)), Pointer: where}
}

func within(at string, n int, least, most *int, of string) error {
	if least != nil && n < *least {
		return wrong(at, "needs at least %d%s", *least, of)
	}
	if most != nil && n > *most {
		return wrong(at, "can be at most %d%s", *most, of)
	}
	return nil
}

func (s *schema) checkFields(fields map[string]any, at string) error {
	for _, name := range s.Required {
		if _, ok := fields[name]; !ok {
			return wrong(at, "needs %s", name)
		}
	}
	for _, name := range sortedKeys(fields) {
		property, ok := s.Properties[name]
		if !ok && s.Closed != nil {
			return &Error{Code: InvalidParams, Message: "there is no " + strconv.Quote(name) + " here; send " + strings.Join(sortedKeys(s.Properties), ", "), Pointer: at + "/" + name}
		}
		if ok {
			if err := property.check(fields[name], at+"/"+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func inputs(properties map[string]*schema, required ...string) *schema {
	return &schema{Type: "object", Properties: properties, Required: required, Closed: new(false)}
}

// parse reads one JSON value. It keeps a number as it was written, in a jsontext.Value.
func parse(data []byte) (any, error) {
	in := jsontext.NewDecoder(bytes.NewReader(data))
	value, err := parseNext(in)
	if err != nil {
		return nil, err
	}
	if _, err := in.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}

func parseNext(in *jsontext.Decoder) (any, error) {
	switch in.PeekKind() { //nolint:exhaustive // A mistake ends up in the last read.
	case '{':
		return parseObject(in)
	case '[':
		if _, err := in.ReadToken(); err != nil {
			return nil, err
		}
		list := []any{}
		for in.PeekKind() != ']' {
			value, err := parseNext(in)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err := in.ReadToken()
		return list, err
	case '0':
		value, err := in.ReadValue()
		return value.Clone(), err
	}
	var value any
	err := json.UnmarshalDecode(in, &value)
	return value, err
}

func parseObject(in *jsontext.Decoder) (map[string]any, error) {
	if _, err := in.ReadToken(); err != nil {
		return nil, err
	}
	fields := map[string]any{}
	for in.PeekKind() != '}' {
		name, err := in.ReadToken()
		if err != nil {
			return nil, err
		}
		key := name.String()
		if fields[key], err = parseNext(in); err != nil {
			return nil, err
		}
	}
	_, err := in.ReadToken()
	return fields, err
}

// encode writes the same JSON for the same value, since digests are made of it.
func encode(value any) ([]byte, error) { return json.Marshal(value, json.Deterministic(true)) }

// into fills a struct from fields that its schema has checked.
func into[T any](fields map[string]any) (T, error) {
	var out T
	data, err := encode(fields)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	return out, err
}
