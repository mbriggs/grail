// Package accept compares an explicit response format with an HTML default.
package accept

import (
	"mime"
	"net/http"
	"strconv"
)

// Prefers breaks ties in request order. A bare wildcard leaves the choice
// to the server and never opts a browser into the alternative.
func Prefers(header http.Header, alternative string) bool {
	var best float64
	var selected bool
	for _, line := range header.Values("Accept") {
		for line != "" {
			var part string
			part, line = cut(line)
			typ, params, err := mime.ParseMediaType(part)
			if err != nil || (typ != alternative && typ != "text/html" && typ != "*/*") {
				continue
			}
			q := 1.0
			if raw, ok := params["q"]; ok {
				q, err = strconv.ParseFloat(raw, 64)
				if err != nil || q > 1 {
					continue
				}
			} else if typ == "*/*" {
				continue
			}
			if q > best {
				best, selected = q, typ == alternative
			}
		}
	}
	return selected
}

// Commas inside quoted parameter values belong to the same media range.
func cut(line string) (string, string) {
	quoted := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case ',':
			if !quoted {
				return line[:i], line[i+1:]
			}
		}
	}
	return line, ""
}
