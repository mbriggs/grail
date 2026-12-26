package helper

import (
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"regexp"
	"strings"

	"github.com/jinzhu/inflection"
)

// TruncateOptions set the longest result, including the omission mark.
type TruncateOptions struct {
	Length    *int
	Omission  *string
	Separator string
}

// TextOr returns fallback when the value is nil or blank, as in
// TextOr(data.Nickname, "No nickname").
func (Base) TextOr(value Content, fallback string) string {
	if text := Text(value); strings.TrimSpace(text) != "" {
		return text
	}
	return fallback
}

// Truncate shortens text to 30 characters by default. A separator such as " "
// moves the cut back to the end of a word.
func (Base) Truncate(text string, options ...TruncateOptions) string {
	o := first(options)
	length, omission := 30, "..."
	override(&length, o.Length)
	override(&omission, o.Omission)
	runes := []rune(text)
	if len(runes) <= length {
		return text
	}
	room := length - len([]rune(omission))
	if room < 0 {
		return omission
	}
	stop := room
	if o.Separator != "" {
		mark := []rune(o.Separator)
		for i := min(room, len(runes)-len(mark)); i >= 0; i-- {
			if string(runes[i:i+len(mark)]) == o.Separator {
				stop = i
				break
			}
		}
	}
	return string(runes[:stop]) + omission
}

// PluralOptions supply a plural that the usual English rules get wrong.
type PluralOptions struct{ Plural string }

var one = regexp.MustCompile(`^1(\.0+)?$`)

// Pluralize writes a count and the matching noun, such as 2 reviews.
func (Base) Pluralize(count Number, singular string, options ...PluralOptions) (string, error) {
	a, ok, err := parseNumber(count)
	if err != nil {
		return "", err
	}
	if !ok {
		a.text = "0"
	}
	word := singular
	if !one.MatchString(a.text) {
		if word = first(options).Plural; word == "" {
			word = inflection.Plural(singular)
		}
	}
	return a.text + " " + word, nil
}

// WrapOptions set the longest line and the text placed between lines.
type WrapOptions struct {
	LineWidth     *int
	BreakSequence *string
}

// WordWrap breaks lines at spaces. A word longer than the line stays whole.
func (Base) WordWrap(text string, options ...WrapOptions) (string, error) {
	o := first(options)
	width, mark := 80, "\n"
	override(&width, o.LineWidth)
	override(&mark, o.BreakSequence)
	if width < 1 || width > 1000 {
		return "", errors.New("helper: line width must be between 1 and 1000")
	}
	if text == "" {
		return "", nil
	}
	pattern, err := regexp.Compile(fmt.Sprintf(`(.{1,%d})(?:[\t\v\f\r ]+\n?|\n*\z|\n)|\n`, width))
	if err != nil {
		return "", err
	}
	wrapped := pattern.ReplaceAllString(text, "${1}"+strings.ReplaceAll(mark, "$", "$$"))
	return strings.TrimSuffix(wrapped, mark), nil
}

// ExcerptOptions set how much text surrounds the phrase. A separator such as
// " " counts words instead of characters.
type ExcerptOptions struct {
	Radius    *int
	Omission  *string
	Separator string
}

// Excerpt shows the text around the first match, ignoring case. It is empty
// when the phrase does not occur.
func (Base) Excerpt(text, phrase string, options ...ExcerptOptions) (string, error) {
	o := first(options)
	radius, omission := 100, "..."
	override(&radius, o.Radius)
	override(&omission, o.Omission)
	if radius < 0 {
		return "", errors.New("helper: excerpt radius cannot be negative")
	}
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(phrase))
	found := match.FindString(text)
	if !match.MatchString(text) {
		return "", nil
	}
	if o.Separator != "" {
		for word := range strings.SplitSeq(text, o.Separator) {
			if match.MatchString(word) {
				found = word
				break
			}
		}
	}
	before, after, _ := strings.Cut(text, found)
	cut := func(part string, last bool) (string, string) {
		pieces := strings.Split(part, o.Separator) // An empty separator splits characters.
		if o.Separator != "" {
			kept := pieces[:0]
			for _, piece := range pieces {
				if piece != "" {
					kept = append(kept, piece)
				}
			}
			pieces = kept
		}
		mark := ""
		if len(pieces) > radius {
			mark = omission
			if last {
				pieces = pieces[len(pieces)-radius:]
			} else {
				pieces = pieces[:radius]
			}
		}
		return mark, strings.Join(pieces, o.Separator)
	}
	prefix, before := cut(before, true)
	postfix, after := cut(after, false)
	if before != "" {
		before += o.Separator
	}
	if after != "" {
		after = o.Separator + after
	}
	return prefix + strings.TrimSpace(before+found+after) + postfix, nil
}

// List is a slice of text, numbers or HTML.
type List any

func items(list List) ([]string, error) {
	v := reflect.ValueOf(list)
	if !v.IsValid() {
		return nil, nil
	}
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		return nil, fmt.Errorf("helper: expected a list, got %T", list)
	}
	var out []string
	for i := range v.Len() {
		item := v.Index(i).Interface()
		if nested, ok := item.([]any); ok {
			more, err := items(nested)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
			continue
		}
		text, err := content(item)
		if err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, nil
}

// SafeJoin joins a list. It escapes text and keeps HTML from other helpers.
func (Base) SafeJoin(list List, separator Content) (template.HTML, error) {
	parts, err := items(list)
	if err != nil {
		return "", err
	}
	mark, err := content(separator)
	return trusted(strings.Join(parts, mark)), err
}

// SentenceOptions set the text between items.
type SentenceOptions struct{ WordsConnector, TwoWordsConnector, LastWordConnector *string }

// ToSentence joins a list as "a, b, and c".
func (Base) ToSentence(list List, options ...SentenceOptions) (template.HTML, error) {
	o := first(options)
	words, two, last := ", ", " and ", ", and "
	override(&words, o.WordsConnector)
	override(&two, o.TwoWordsConnector)
	override(&last, o.LastWordConnector)
	parts, err := items(list)
	if err != nil {
		return "", err
	}
	switch n := len(parts); n {
	case 0:
		return "", nil
	case 1:
		return trusted(parts[0]), nil
	case 2:
		return trusted(parts[0] + escape(two) + parts[1]), nil
	default:
		return trusted(strings.Join(parts[:n-1], escape(words)) + escape(last) + parts[n-1]), nil
	}
}
