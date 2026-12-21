// Package browser parses self-reported user agents for UI compatibility.
package browser

import (
	"regexp"
	"strconv"
	"strings"
)

// Versions gives the minimum dotted versions required by a UI.
// Empty fields leave a family unrestricted. User agents are self-reported,
// so this is a compatibility hint and must never grant access.
type Versions struct {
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
func (v Versions) Allows(agent string) bool {
	if agent == "" || crawlerAgent.MatchString(agent) {
		return true
	}
	if strings.Contains(agent, "MSIE ") || strings.Contains(agent, "Trident/") && strings.Contains(agent, "rv:") {
		return !v.BlockIE
	}
	name, version := browserProduct(agent, false)
	switch name {
	case "Chrome":
		return atLeastVersion(version, v.Chrome)
	case "Opera":
		return atLeastVersion(version, v.Opera)
	case "Firefox":
		return atLeastVersion(version, v.Firefox)
	case "Safari":
		return atLeastVersion(version, v.Safari)
	}
	return true
}

// Info describes a self-reported client for display. Unknown fields
// are empty. System names omit OS versions and hardware identifiers.
type Info struct{ Browser, Version, System string }

// Parse extracts a known browser name, dotted version and system
// for help text or saved device labels. Use Versions.Allows for
// compatibility checks. A browser can advertise another engine's version.
func Parse(agent string) Info {
	name, version := browserProduct(agent, true)
	if len(version) > 32 || !dottedVersion.MatchString(version) {
		version = ""
	}
	return Info{name, version, browserSystem(agent)}
}

var dottedVersion = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*$`)

func browserSystem(agent string) string {
	// Android also advertises Linux. Prefer the more specific label.
	for _, system := range []string{"iPhone", "iPad", "Android", "Macintosh", "Windows", "CrOS", "Linux"} {
		if !strings.Contains(agent, system) {
			continue
		}
		switch system {
		case "Macintosh":
			return "macOS"
		case "CrOS":
			return "ChromeOS"
		}
		return system
	}
	return ""
}

type browserTokens struct {
	chrome, firefox, opera, version string
	webkit, safari                  bool
}

func browserProduct(agent string, display bool) (string, string) {
	var products browserTokens
	for field := range strings.FieldsSeq(agent) {
		name, number, ok := strings.Cut(field, "/")
		if !ok {
			continue
		}
		if product, done := browserOverride(name, display); done {
			if product == "" {
				return "", ""
			}
			return product, number
		}
		switch name {
		case "Chrome", "CriOS":
			products.chrome = number
		case "HeadlessChrome":
			// Rails omits this product from its products.version check. For help
			// text it identifies Chrome despite the trailing Safari token.
			if display {
				products.chrome = number
			}
		case "Firefox":
			products.firefox = number
		case "OPR":
			products.opera = number
		case "AppleWebKit":
			products.webkit = true
		case "Safari":
			products.safari = true
		case "Version":
			products.version = number
		}
	}
	return products.identify(agent, display)
}

// Some products identify themselves after a compatible browser. The
// display name and the product used for version checks can differ.
func browserOverride(name string, display bool) (string, bool) {
	switch name {
	case "Edge", "Edg", "EdgA", "EdgiOS":
		if display {
			return "Edge", true
		}
		return "", name == "Edge"
	case "FxiOS":
		return "Firefox", display
	case "Vivaldi":
		if display {
			return name, true
		}
		return "", true
	case "MicroMessenger":
		return "", true
	}
	return "", false
}

func (products browserTokens) identify(agent string, display bool) (string, string) {

	switch {
	case products.opera != "":
		return "Opera", products.opera
	case strings.HasPrefix(agent, "Opera/"):
		return "Opera", products.version
	case products.chrome != "":
		return "Chrome", products.chrome
	case (products.webkit || display && products.safari) && !strings.Contains(agent, "Android"):
		if products.version == "" {
			if ios := iosVersion.FindStringSubmatch(agent); ios != nil {
				products.version = strings.ReplaceAll(ios[1], "_", ".")
			}
		}
		return "Safari", products.version
	case products.firefox != "":
		return "Firefox", products.firefox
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
