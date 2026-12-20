// Package mailid validates inline references shared by incoming and outgoing mail.
package mailid

import "regexp"

// Use the same spelling on the wire and in HTML, without escapes or brackets.
var contentID = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*@[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*$`)

// Valid reports whether id is safe for Grail's unescaped cid references.
func Valid(id string) bool { return len(id) <= 980 && contentID.MatchString(id) }
