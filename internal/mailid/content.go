// Package mailid validates inline references shared by incoming and outgoing mail.
package mailid

import "regexp"

// Use the same spelling on the wire and in HTML, without escapes or brackets.
var contentID = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*@[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*$`)

// Valid reports whether id is safe for Grail's unescaped cid references.
func Valid(id string) bool { return fits(id) && contentID.MatchString(id) }

var localID = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*$`)

// Incoming also accepts local identifiers emitted by mail clients.
// Outgoing identifiers still require a domain.
func Incoming(id string) bool { return Valid(id) || fits(id) && localID.MatchString(id) }

func fits(id string) bool { return len(id) <= 980 }
