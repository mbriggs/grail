package webtest

import (
	"bytes"
	"fmt"
	"mime"
	"net/http/httptest"
	"strings"

	"golang.org/x/net/html"
)

// Keep a failure readable when the page is large.
const (
	maxAlerts  = 3
	maxExcerpt = 200
)

// explain says what an unexpected response tells the reader.
func explain(w *httptest.ResponseRecorder) string {
	header := w.Result().Header
	if location := header.Get("Location"); location != "" && w.Code >= 300 && w.Code < 400 {
		return fmt.Sprintf(" (redirects to %q)", location)
	}
	if allow := header.Values("Allow"); len(allow) != 0 {
		return fmt.Sprintf(" (allows %s)", strings.Join(allow, ", "))
	}
	switch media, _, _ := mime.ParseMediaType(header.Get("Content-Type")); media {
	case "text/html":
		if found := alerts(w.Body.Bytes()); len(found) != 0 {
			return fmt.Sprintf(" (alerts: %s)", strings.Join(found, ", "))
		}
	case "text/plain":
		if text := strings.TrimSpace(w.Body.String()); text != "" {
			return fmt.Sprintf(" (%q)", shorten(text))
		}
	}
	return ""
}

// alerts quotes the messages that a rejected form shows.
func alerts(body []byte) []string {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	var found []string
	for n := range doc.Descendants() {
		if !isAlert(n) || inTemplate(n) {
			continue
		}
		text := visibleText(n)
		if text == "" {
			continue
		}
		if len(found) == maxAlerts {
			return append(found, "...")
		}
		found = append(found, fmt.Sprintf("%q", shorten(text)))
	}
	return found
}

func isAlert(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "role" {
			return a.Val == "alert"
		}
	}
	return false
}

func visibleText(n *html.Node) string {
	var words []string
	for child := range n.Descendants() {
		if child.Type == html.TextNode && bodyText(child) {
			words = append(words, strings.Fields(child.Data)...)
		}
	}
	return strings.Join(words, " ")
}

func shorten(text string) string {
	if runes := []rune(text); len(runes) > maxExcerpt {
		return string(runes[:maxExcerpt]) + "..."
	}
	return text
}
