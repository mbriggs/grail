// Package helper supplies the template functions that need no request: links,
// tags, numbers and text. Pages, mail, jobs and broadcasts can all call them.
//
// A template calls a helper by its bare name and passes options by name.
//
//	{{ LinkTo("Edit", path, class: "btn", data: {turbo_frame: "_top"}) }}
//
// To change one for a whole application, embed Base in the application's helper
// and declare a method with the same name.
package helper

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"strconv"
	"strings"
)

// Base holds no state, so one value can serve every request.
type Base struct{}

// Funcs lists plain Go functions that templates can call by name. Return it from a
// method named Funcs on the application's helper:
//
//	func (ApplicationHelper) Funcs() helper.Funcs {
//		return helper.Funcs{"ArtistName": catalog.ArtistName}
//	}
//
// Templates check each call's arguments when they load, as they do for a method. The
// list is read then, from an empty helper, so it can't depend on the request.
// Return the same functions each time, since a process compiles an embedded template once.
type Funcs map[string]any

// Number accepts any integer, float, decimal text or decimal type, including
// pgtype.Numeric. Templates check the argument's type when they load.
type Number any

// Valuer matches database decimal types without importing a driver.
type Valuer interface{ Value() (driver.Value, error) }

// LiteralChecker lets a named type, such as an icon's name, refuse a value that is written
// in a template. It runs once for each, when the template loads and before any request.
// Values from Go aren't checked.
type LiteralChecker interface{ CheckLiteral() error }

// Content is text to escape, or HTML that another helper returned.
type Content any

// Block renders the body of a do ... end call.
type Block = func() (template.HTML, error)

// Rails and html/template escape quotes differently. Match Rails, since these
// helpers follow its output.
var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;", "\x00", "\uFFFD")

func escape(s string) string { return escaper.Replace(s) }

func trusted(s string) template.HTML {
	// #nosec G203 -- Callers build s from literals and escaped values only.
	//grail:ignore raw-html-sink callers build s from literals and escaped values only
	return template.HTML(s)
}

// present follows a nullable value to what it holds, or returns nil.
func present(v any) any {
	for {
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Pointer {
			return v
		}
		if rv.IsNil() {
			return nil
		}
		if _, ok := v.(fmt.Stringer); ok {
			return v
		}
		v = rv.Elem().Interface()
	}
}

// Text returns a value as plain text for a helper written in Go. Escape it
// before adding it to HTML. A nil pointer gives an empty string.
func Text(v Content) string {
	v = present(v)
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// Escape returns a value for a helper written in Go to put in a page. It escapes
// text and keeps HTML that another helper returned.
func Escape(v Content) (template.HTML, error) {
	text, err := content(v)
	return trusted(text), err
}

func content(v Content) (string, error) {
	v = present(v)
	switch v := v.(type) {
	case nil:
		return "", nil
	case template.HTML:
		return string(v), nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	if text, ok := scalar(v); ok {
		return escape(text), nil
	}
	return "", fmt.Errorf("helper: cannot show %T as text", v)
}

var errURL = errors.New("helper: links accept local paths and http, https, mailto, tel, sms and ftp URLs")

// A browser ignores tabs, line breaks and leading spaces when it looks for a
// scheme. An unrecognized spelling fails here instead of being cleaned up.
func checkURL(raw string) error {
	i := strings.IndexAny(raw, ":/?#")
	if i < 0 || raw[i] != ':' {
		return nil
	}
	switch strings.ToLower(raw[:i]) {
	case "http", "https", "mailto", "tel", "sms", "ftp":
		return nil
	}
	return errURL
}
