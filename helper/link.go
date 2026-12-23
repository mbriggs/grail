package helper

import (
	"html/template"
	"net/url"
	"strings"
)

// LinkOptions are the attributes of a link.
type LinkOptions struct {
	Download string
	Attrs
}

// LinkTo links to a local path or a web, mail or phone URL.
func (Base) LinkTo(label Content, target string, options ...LinkOptions) (template.HTML, error) {
	body, err := content(label)
	if err != nil {
		return "", err
	}
	return link(body, target, first(options))
}

// LinkToBlock links the content of a do ... end block.
func (Base) LinkToBlock(target string, options LinkOptions, block Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return link(string(body), target, options)
}

// LinkToIf shows the label alone when the condition is false.
func (b Base) LinkToIf(condition bool, label Content, target string, options ...LinkOptions) (template.HTML, error) {
	if condition {
		return b.LinkTo(label, target, options...)
	}
	body, err := content(label)
	return trusted(body), err
}

// LinkToUnless shows the label alone when the condition is true.
func (b Base) LinkToUnless(condition bool, label Content, target string, options ...LinkOptions) (template.HTML, error) {
	return b.LinkToIf(!condition, label, target, options...)
}

func link(body, target string, o LinkOptions) (template.HTML, error) {
	if err := checkURL(target); err != nil {
		return "", err
	}
	own := []string{"href", target}
	if o.Download != "" {
		own = append(own, "download", o.Download)
	}
	return openTag("a", o.Attrs, own...).wrap("a", body)
}

func first[T any](options []T) T {
	if len(options) == 0 {
		var zero T
		return zero
	}
	return options[0]
}

// MailOptions fill in the message that a mail link opens.
type MailOptions struct {
	Subject, Body, ReplyTo string
	CC                     string `option:"cc"`
	BCC                    string `option:"bcc"`
	Attrs
}

// MailTo links to an email address. An empty label shows the address.
func (Base) MailTo(address string, label Content, options ...MailOptions) (template.HTML, error) {
	o := first(options)
	if label == nil || label == "" {
		label = address
	}
	body, err := content(label)
	if err != nil {
		return "", err
	}
	var query []string
	for _, field := range [][2]string{{"cc", o.CC}, {"bcc", o.BCC}, {"body", o.Body}, {"subject", o.Subject}, {"reply-to", o.ReplyTo}} {
		if field[1] != "" {
			query = append(query, field[0]+"="+component(field[1]))
		}
	}
	target := "mailto:" + strings.ReplaceAll(component(address), "%40", "@")
	if len(query) > 0 {
		target += "?" + strings.Join(query, "&")
	}
	return openTag("a", o.Attrs, "href", target).wrap("a", body)
}

func component(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// PhoneLinkOptions add a country code without its plus sign.
type PhoneLinkOptions struct {
	CountryCode string
	Attrs
}

// PhoneTo links to a telephone number. An empty label shows the number.
func (Base) PhoneTo(number string, label Content, options ...PhoneLinkOptions) (template.HTML, error) {
	o := first(options)
	return phoneLink("tel:", number, "", label, o)
}

// MessageOptions fill in the text message that a link opens.
type MessageOptions struct {
	CountryCode, Body string
	Attrs
}

// SMSTo links to a new text message. An empty label shows the number.
func (Base) SMSTo(number string, label Content, options ...MessageOptions) (template.HTML, error) {
	o := first(options)
	suffix := ";"
	if o.Body != "" {
		suffix += "?&body=" + component(o.Body)
	}
	return phoneLink("sms:", number, suffix, label, PhoneLinkOptions{CountryCode: o.CountryCode, Attrs: o.Attrs})
}

func phoneLink(scheme, number, suffix string, label Content, o PhoneLinkOptions) (template.HTML, error) {
	if label == nil || label == "" {
		label = number
	}
	body, err := content(label)
	if err != nil {
		return "", err
	}
	if o.CountryCode != "" {
		scheme += "+" + component(o.CountryCode)
	} else if rest, global := strings.CutPrefix(number, "+"); global {
		// The plus of an international number is part of the link's syntax.
		scheme, number = scheme+"+", rest
	}
	return openTag("a", o.Attrs, "href", scheme+component(number)+suffix).wrap("a", body)
}
