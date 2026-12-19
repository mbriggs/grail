package imports

import (
	"cmp"
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Markup converts source text to input for richtext.Scan. The caller maps
// each mentioned person to a signed local user token, never a display name.
func (p Plan) Markup(m Message, sign func(Person) (string, error)) (string, error) {
	f := formatter{plan: p, sign: sign, mentions: slices.Clone(m.Mentions)}
	slices.SortStableFunc(f.mentions, func(a, b Person) int { return len(b.Name) - len(a.Name) })
	var out strings.Builder
	for _, part := range m.Parts {
		f.blocks(&out, strings.ReplaceAll(part, "\x00", "�"))
		if f.err != nil {
			return "", f.err
		}
	}
	return out.String(), nil
}

type formatter struct {
	plan     Plan
	mentions []Person
	sign     func(Person) (string, error)
	err      error
}

var language = regexp.MustCompile(`^[\w+-]*$`)

func (f *formatter) blocks(out *strings.Builder, s string) {
	const fence = "```"
	for {
		before, tail, ok := strings.Cut(s, fence)
		code, rest, closed := strings.Cut(tail, fence)
		if !ok || !closed {
			f.paragraphs(out, s)
			return
		}
		f.paragraphs(out, before)
		if f.plan.Source == "slack" {
			code = strings.TrimSpace(code)
		} else {
			if lang, body, ok := strings.Cut(code, "\n"); ok && language.MatchString(lang) {
				code = body
			}
			code = strings.TrimSuffix(strings.TrimSuffix(code, "\n"), "\r")
		}
		out.WriteString("<pre>" + f.code(code) + "</pre>")
		s = rest
	}
}

func (f *formatter) paragraphs(out *strings.Builder, s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	var tag string
	rest := false
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSuffix(line, "\r")
		body, quoted, all := f.quote(line, rest)
		rest = all
		next := "p"
		if quoted {
			next = "blockquote"
		}
		if tag == next {
			out.WriteString("<br>")
		} else {
			if tag != "" {
				out.WriteString("</" + tag + ">")
			}
			tag = next
			out.WriteString("<" + tag + ">")
		}
		out.WriteString(f.inline(body))
	}
	out.WriteString("</" + tag + ">")
}

func (f *formatter) quote(line string, rest bool) (string, bool, bool) {
	if f.plan.Source == "slack" {
		if s, ok := strings.CutPrefix(line, "&gt;&gt;&gt;"); ok {
			return strings.TrimSpace(s), true, true
		}
		if s, ok := strings.CutPrefix(line, "&gt;"); ok && !rest {
			return strings.TrimSpace(s), true, false
		}
	} else {
		if s, ok := strings.CutPrefix(line, ">>> "); ok {
			return s, true, true
		}
		if !rest && (line == ">" || strings.HasPrefix(line, "> ")) {
			return strings.TrimSpace(line[1:]), true, false
		}
	}
	return line, rest, rest
}

var (
	slackToken    = regexp.MustCompile(`<[^<>\n]+>`)
	slackInline   = regexp.MustCompile("`[^`]+`|" + `<[^<>\n]+>|:[a-z0-9_+'-]+(?:::skin-tone-\d)?:`)
	discordInline = regexp.MustCompile("`[^`]+`|" + `\[[^\]]+\]\(https?://[^)\s]+\)|https?://[^\s<>]+|<a?:\w+:\d+>|@`)
	inlineCode    = regexp.MustCompile("`[^`]+`")
	slackEscapes  = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
)

func (f *formatter) escape(s string) string {
	if f.plan.Source == "slack" {
		s = slackEscapes.Replace(s)
	}
	return html.EscapeString(s)
}

func (f *formatter) code(s string) string {
	if f.plan.Source == "slack" {
		s = slackToken.ReplaceAllStringFunc(s, func(t string) string { url, _, _ := strings.Cut(t[1:len(t)-1], "|"); return url })
	}
	return f.escape(s)
}

// Keep links, code and attachments opaque to styling. Each separator
// consumes one fragment in order. Source NULs were replaced before parsing.
func (f *formatter) inline(line string) string {
	tokens, styles := discordInline, discordStyles
	if f.plan.Source == "slack" {
		tokens, styles = slackInline, slackStyles
	}
	var text strings.Builder
	var fragments []string
	for {
		hit := tokens.FindStringIndex(line)
		if hit == nil {
			break
		}
		text.WriteString(f.escape(line[:hit[0]]))
		token := line[hit[0]:hit[1]]
		line = line[hit[1]:]
		var part string
		switch {
		case token[0] == '`':
			part = "<code>" + f.code(token[1:len(token)-1]) + "</code>"
		case f.plan.Source == "slack":
			part = f.slack(token)
		case token == "@":
			part, line = f.discordMention(line)
		case token[0] == '[':
			label, url, _ := strings.Cut(token[1:len(token)-1], "](")
			part = f.link(url, label)
		case token[0] == '<':
			_, name, _ := strings.Cut(token, ":")
			name, _, _ = strings.Cut(name, ":")
			part = ":" + name + ":"
		default:
			part = f.escape(token)
		}
		text.WriteByte(0)
		fragments = append(fragments, part)
	}
	text.WriteString(f.escape(line))
	result := text.String()
	for _, style := range styles {
		result = style.apply(result, f.plan.Source == "slack")
	}
	var out strings.Builder
	for _, part := range fragments {
		var before string
		before, result, _ = strings.Cut(result, "\x00")
		out.WriteString(before)
		out.WriteString(part)
	}
	out.WriteString(result)
	return out.String()
}

func (f *formatter) link(url, label string) string {
	var out strings.Builder
	out.WriteString(`<a href="` + f.escape(url) + `">`)
	for {
		hit := inlineCode.FindStringIndex(label)
		if hit == nil {
			break
		}
		out.WriteString(f.escape(label[:hit[0]]))
		out.WriteString("<code>" + f.code(label[hit[0]+1:hit[1]-1]) + "</code>")
		label = label[hit[1]:]
	}
	out.WriteString(f.escape(label) + "</a>")
	return out.String()
}

func (f *formatter) slack(token string) string {
	inside := token[1 : len(token)-1]
	if token[0] == ':' {
		return slackEmoji(inside)
	}
	key, label, _ := strings.Cut(inside, "|")
	switch {
	case strings.HasPrefix(key, "@U") || strings.HasPrefix(key, "@W"):
		return f.mention(f.plan.person(key[1:], profile{}))
	case strings.HasPrefix(key, "#"):
		for _, r := range f.plan.Rooms {
			if r.Kind == "channels" && r.ID == key[1:] {
				return "#" + f.escape(cmp.Or(label, r.Name, r.ID))
			}
		}
		return "#" + f.escape(cmp.Or(label, key[1:]))
	case key == "!here" || key == "!channel" || key == "!everyone":
		return "@" + key[1:]
	}
	scheme, _, _ := strings.Cut(key, ":")
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto":
		return f.link(key, cmp.Or(label, strings.TrimPrefix(key, "mailto:")))
	}
	return f.escape(cmp.Or(label, key))
}

func (f *formatter) discordMention(s string) (string, string) {
	for _, u := range f.mentions {
		if tail, ok := strings.CutPrefix(s, u.Name); ok && u.Name != "" && !alnum(tail) {
			return f.mention(u), tail
		}
	}
	return "@", s
}

func (f *formatter) mention(u Person) string {
	if f.err != nil {
		return ""
	}
	if f.sign == nil || u.ID == "" {
		f.err = ErrUnreadable
		return ""
	}
	var token string
	token, f.err = f.sign(u)
	if token == "" && f.err == nil {
		f.err = ErrUnreadable
	}
	return `<action-text-attachment sgid="` + html.EscapeString(token) + `"></action-text-attachment>`
}

type style struct{ marker, tag string }

var slackStyles = []style{{"*", "strong"}, {"_", "em"}, {"~", "s"}}
var discordStyles = []style{{"**", "strong"}, {"__", "u"}, {"*", "em"}, {"_", "em"}, {"~~", "s"}, {"||", ""}}

func alnum(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func (st style) apply(s string, slack bool) string {
	var out strings.Builder
	start := 0
	for i := 0; i < len(s); {
		n := strings.Index(s[i:], st.marker)
		if n < 0 {
			break
		}
		pos := i + n
		i = pos + len(st.marker)
		prev, _ := utf8.DecodeLastRuneInString(s[:pos])
		next, _ := utf8.DecodeRuneInString(s[i:])
		if unicode.IsLetter(prev) || unicode.IsNumber(prev) || unicode.IsSpace(next) || slack && prev == rune(st.marker[0]) {
			continue
		}
		end := st.close(s[i:], slack)
		if end < 0 {
			if !slack {
				break
			}
			continue
		}
		out.WriteString(s[start:pos])
		body := s[i : i+end]
		if st.tag != "" {
			body = "<" + st.tag + ">" + body + "</" + st.tag + ">"
		}
		out.WriteString(body)
		i += end + len(st.marker)
		start = i
	}
	if start == 0 {
		return s
	}
	out.WriteString(s[start:])
	return out.String()
}

// Slack stops at the first marker, which may itself be the last
// character of the span. Discord keeps looking for a closing boundary.
func (st style) close(s string, slack bool) int {
	for i := 0; i < len(s); {
		n := strings.Index(s[i:], st.marker)
		if n < 0 {
			break
		}
		end := i + n
		i = end + len(st.marker)
		if slack && strings.HasPrefix(s[i:], st.marker) {
			end++
			i++
		}
		prev, _ := utf8.DecodeLastRuneInString(s[:end])
		if end > 0 && !unicode.IsSpace(prev) && !alnum(s[i:]) && !(slack && strings.HasPrefix(s[i:], st.marker)) {
			return end
		}
		if slack {
			break
		}
	}
	return -1
}
