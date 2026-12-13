package migrate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Inspect statement starts only. SQLite itself parses and executes the entire
// script, including trigger bodies and quoted strings containing semicolons.
var sqliteToken = regexp.MustCompile("(?s)^(?:[\\s\\x0b\\x{feff}]+|--[^\\n]*|/\\*.*?(?:\\*/|$)|'(?:''|[^'])*'|\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|\\[[^\\]]*\\]|[a-zA-Z_][a-zA-Z_0-9$]*|.)")

func sqliteTrivia(token string) bool {
	return strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") || strings.Trim(token, " \t\n\r\v\f\ufeff") == ""
}

// Copy adds a provenance comment. Only inspect the header so a marker
// inside a multiline SQL literal cannot disable foreign keys.
func (s script) rebuild() bool {
	for rest := s.sql; rest != ""; {
		token := sqliteToken.FindString(rest)
		if !sqliteTrivia(token) {
			return false
		}
		if strings.TrimSpace(token) == "---- grail: sqlite-rebuild ----" {
			return true
		}
		rest = rest[len(token):]
	}
	return false
}

func (step change) validateSQLite() error {
	if step.rebuild() && step.outsideTx {
		return errors.New("sqlite-rebuild requires a transaction")
	}
	if strings.ContainsRune(step.sql, 0) {
		return errors.New("NUL in SQLite script")
	}
	var seen, trigger bool
	var prefix string
	for rest := step.sql; rest != ""; {
		token := sqliteToken.FindString(rest)
		rest = rest[len(token):]
		if sqliteTrivia(token) {
			continue
		}
		if token == ";" {
			prefix = ""
			continue
		}
		seen = true
		word := strings.ToUpper(token)
		switch prefix {
		case "":
			switch word {
			case "END":
				if !trigger {
					return errors.New("migration cannot end the runner transaction")
				}
				trigger = false
			case "BEGIN", "COMMIT", "ROLLBACK":
				return fmt.Errorf("migration cannot control the runner transaction with %s", word)
			}
			prefix = word
		case "CREATE":
			if word == "TEMP" || word == "TEMPORARY" {
				continue
			}
			trigger = word == "TRIGGER"
			prefix = "other"
		}
	}
	if !seen {
		if step.down {
			return ErrIrreversible
		}
		return errors.New("empty up migration")
	}
	return nil
}
