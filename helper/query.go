package helper

import (
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// A form sets these itself. One from a link must not change the request's method.
var formControls = []string{"_method", "authenticity_token"}

// fieldValues turns one value into the text of a form's fields. A list gives several,
// in its order, and nil gives none.
func fieldValues(name string, v any) ([]string, error) {
	v = present(v)
	switch v := v.(type) {
	case nil:
		return nil, nil
	case bool:
		return []string{strconv.FormatBool(v)}, nil
	}
	if text, ok := scalar(v); ok {
		return []string{text}, nil
	}
	list := reflect.ValueOf(v)
	if list.Kind() != reflect.Slice || list.Type().Elem().Kind() == reflect.Uint8 {
		return nil, fmt.Errorf("helper: %q can't send %T", name, v)
	}
	var out []string
	for i := range list.Len() {
		item := present(list.Index(i).Interface())
		if reflect.ValueOf(item).Kind() == reflect.Slice {
			return nil, fmt.Errorf("helper: %q can't send a list inside a list", name)
		}
		values, err := fieldValues(name, item)
		if err != nil {
			return nil, err
		}
		out = append(out, values...)
	}
	return out, nil
}

func hiddenFields(values url.Values, attrs Attrs) (template.HTML, error) {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(values)) {
		for _, value := range values[name] {
			field, err := Element("input", "", attrs, "type", "hidden", "name", name, "value", value)
			if err != nil {
				return "", err
			}
			out.WriteString(string(field))
		}
	}
	return trusted(out.String()), nil
}

// HiddenFieldsOptions name the parts of the query that the form has controls for.
type HiddenFieldsOptions struct {
	Except []string
	Attrs
}

// HiddenFields repeats an address's query as hidden fields, so that a search keeps the
// filters it has no control for. Pass the address of the list, such as the one its page
// links use. The current request can be another one, such as a form's.
//
//	{{ HiddenFields(data.Path(), except: ["q", "page"]) }}
func (Base) HiddenFields(address string, options ...HiddenFieldsOptions) (template.HTML, error) {
	_, values, err := parseAddress(address)
	if err != nil {
		return "", err
	}
	o := first(options)
	for _, name := range slices.Concat(formControls, o.Except) {
		delete(values, name)
	}
	return hiddenFields(values, o.Attrs)
}

// PathWith returns an address with parts of its query changed. Nil removes one, and a
// list repeats its name.
//
//	{{ LinkTo("Next", PathWith(data.Path(), {page: data.Next})) }}
func (Base) PathWith(address string, changes map[string]any) (string, error) {
	u, values, err := parseAddress(address)
	if err != nil {
		return "", err
	}
	for name, v := range changes {
		list, err := fieldValues(name, v)
		if err != nil {
			return "", err
		}
		delete(values, name)
		if len(list) > 0 {
			values[name] = list
		}
	}
	u.RawQuery, u.ForceQuery = values.Encode(), false
	return u.String(), nil
}

func parseAddress(address string) (*url.URL, url.Values, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, nil, errors.New("helper: can't read the address")
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, nil, errors.New("helper: can't read the address's query")
	}
	return u, values, nil
}
