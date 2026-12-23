package helper

import (
	"errors"
	"html/template"
	"regexp"
	"strings"
	"time"

	"github.com/mbriggs/grail/richtext"
)

// ParagraphOptions style each paragraph. WrapperTag replaces <p>.
type ParagraphOptions struct {
	WrapperTag string
	Attrs
}

var (
	blankLines  = regexp.MustCompile(`\n\n+`)
	unformatted = regexp.MustCompile(`(?is)<pre\b.*?</pre>|<textarea\b.*?</textarea>|<[a-z/](?:"[^"]*"|'[^']*'|[^'">])*>`)
)

// HTML cannot contain NUL, so it stands in for a line break to keep.
const keptBreak = "\x00"

// SimpleFormat turns blank lines into paragraphs and other line breaks into
// <br>. It escapes text. Pass the result of Sanitize to keep some markup.
func (Base) SimpleFormat(text Content, options ...ParagraphOptions) (template.HTML, error) {
	body, err := content(text)
	if err != nil {
		return "", err
	}
	o := first(options)
	if o.WrapperTag == "" {
		o.WrapperTag = "p"
	}
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	// A line break inside a tag or preformatted text already means something.
	body = unformatted.ReplaceAllStringFunc(body, func(s string) string { return strings.ReplaceAll(s, "\n", keptBreak) })
	var out []string
	for _, paragraph := range blankLines.Split(body, -1) {
		if paragraph == "" && body != "" {
			continue
		}
		// A break at either end separates nothing.
		inner := strings.Trim(paragraph, "\n")
		paragraph = strings.Replace(paragraph, inner, strings.ReplaceAll(inner, "\n", "\n<br>"), 1)
		item, err := Element(o.WrapperTag, trusted(paragraph), o.Attrs)
		if err != nil {
			return "", err
		}
		out = append(out, string(item))
	}
	return trusted(strings.ReplaceAll(strings.Join(out, "\n\n"), keptBreak, "\n")), nil
}

// Sanitize keeps headings, basic formatting, lists, tables, code and web links from
// untrusted HTML. It removes everything else, including images, classes, styles
// and scripts. The list is fixed. Use package richtext to resolve attachments.
func (Base) Sanitize(source string) (template.HTML, error) {
	content, err := richtext.Parse(source)
	return content.HTML, err
}

// StripTags returns the text of untrusted HTML. A template escapes it again.
func (Base) StripTags(source string) (string, error) {
	content, err := richtext.Parse(source)
	return content.Text, err
}

// Highlight wraps each phrase it finds in <mark>, ignoring case. Give one phrase
// or a list, usually a search. It escapes the text.
func (Base) Highlight(text string, phrases Tokens) (template.HTML, error) {
	var words []string
	switch v := present(phrases).(type) {
	case nil:
	case []string:
		words = v
	case []any:
		for _, word := range v {
			words = append(words, Text(word))
		}
	case map[string]bool, map[string]any:
		return "", errors.New("helper: Highlight takes a phrase or a list of phrases")
	default:
		words = []string{Text(v)}
	}
	var patterns []string
	for _, word := range words {
		if strings.TrimSpace(word) != "" {
			patterns = append(patterns, regexp.QuoteMeta(word))
		}
	}
	if len(patterns) == 0 {
		return trusted(escape(text)), nil
	}
	pattern, err := regexp.Compile("(?i)" + strings.Join(patterns, "|"))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	last := 0
	for _, at := range pattern.FindAllStringIndex(text, -1) {
		out.WriteString(escape(text[last:at[0]]) + "<mark>" + escape(text[at[0]:at[1]]) + "</mark>")
		last = at[1]
	}
	out.WriteString(escape(text[last:]))
	return trusted(out.String()), nil
}

// TimeOptions choose the visible text. Format uses Go's reference time, as in
// format: "2 Jan 2006".
type TimeOptions struct {
	Format string
	Attrs
}

// TimeTag writes a time that scripts and assistive software can read exactly.
func (Base) TimeTag(at time.Time, options ...TimeOptions) (template.HTML, error) {
	o := first(options)
	if o.Format == "" {
		o.Format = "January 02, 2006 15:04"
	}
	return Element("time", trusted(escape(at.Format(o.Format))), o.Attrs, "datetime", at.Format(time.RFC3339))
}

// TimeTagBlock shows the content of a do ... end block, such as TimeAgoInWords.
func (Base) TimeTagBlock(at time.Time, options TimeOptions, block Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return Element("time", body, options.Attrs, "datetime", at.Format(time.RFC3339))
}
