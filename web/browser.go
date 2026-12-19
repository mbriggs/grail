package web

import (
	"regexp"
	"strconv"
	"strings"
)

// BrowserVersions gives the minimum dotted versions required by a UI.
// Empty fields leave a family unrestricted. User agents are self-reported,
// so this is a compatibility hint and must never grant access.
type BrowserVersions struct {
	Chrome, Firefox, Opera, Safari string
	BlockIE                        bool
}

var iosVersion = regexp.MustCompile(`CPU (?:iPhone |iPod )?OS ([0-9_]+) like Mac OS X`)

// Rails checks the application product and comments. A later product
// such as Twitterbot on a Safari preview does not identify the client.
var crawlerAgent = regexp.MustCompile(`^[^/ (\t]*bot|\([^()]*(?i:bot)[^()]*\)|(?:^|[ \t])Chrome-Lighthouse(?:[ \t/]|$)`)

// Allows passes unrecognized clients, missing versions and common crawlers.
// Chromium derivatives reporting Chrome use that version unless they
// advertise a distinct Opera, legacy Edge or Vivaldi product.
func (v BrowserVersions) Allows(agent string) bool {
	if agent == "" || crawlerAgent.MatchString(agent) {
		return true
	}
	if strings.Contains(agent, "MSIE ") || strings.Contains(agent, "Trident/") && strings.Contains(agent, "rv:") {
		return !v.BlockIE
	}
	got, minimum := v.version(agent)
	return atLeastVersion(got, minimum)
}

func (v BrowserVersions) version(agent string) (string, string) {
	var chrome, firefox, opera, version string
	var webkit bool
	for field := range strings.FieldsSeq(agent) {
		name, number, ok := strings.Cut(field, "/")
		if !ok {
			continue
		}
		switch name {
		case "Edge", "Vivaldi", "MicroMessenger":
			return "", ""
		case "Chrome", "CriOS":
			chrome = number
		case "Firefox":
			firefox = number
		case "OPR":
			opera = number
		case "AppleWebKit":
			webkit = true
		case "Version":
			version = number
		}
	}
	switch {
	case opera != "":
		return opera, v.Opera
	case strings.HasPrefix(agent, "Opera/"):
		return version, v.Opera
	case chrome != "":
		return chrome, v.Chrome
	case webkit && !strings.Contains(agent, "Android"):
		if version == "" {
			if ios := iosVersion.FindStringSubmatch(agent); ios != nil {
				version = strings.ReplaceAll(ios[1], "_", ".")
			}
		}
		return version, v.Safari
	case firefox != "":
		return firefox, v.Firefox
	}
	return "", ""
}

func atLeastVersion(got, minimum string) bool {
	if got == "" {
		return true
	}
	for minimum != "" {
		var actual, required string
		actual, got, _ = strings.Cut(got, ".")
		required, minimum, _ = strings.Cut(minimum, ".")
		if actual == "" {
			actual = "0"
		}
		a, gotErr := strconv.ParseUint(actual, 10, 32)
		b, minErr := strconv.ParseUint(required, 10, 32)
		if gotErr != nil || minErr != nil {
			return true
		}
		if a != b {
			return a > b
		}
	}
	return true
}
