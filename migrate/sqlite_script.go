package migrate

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Inspect statement starts only. SQLite itself parses and executes the entire
// script, including trigger bodies and quoted strings containing semicolons.
// SQLite accepts non-ASCII bytes in bare identifiers. Splitting one before
// a trailing TO could mistake a transaction name for a savepoint rollback.
var sqliteToken = regexp.MustCompile("(?s)^(?:[\\s\\x0b\\x{feff}]+|--[^\\n]*|/\\*.*?(?:\\*/|$)|'(?:''|[^'])*'|\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|\\[[^\\]]*\\]|[a-zA-Z_\\x80-\\x{10ffff}][a-zA-Z_0-9$\\x80-\\x{10ffff}]*|.)")

func sqliteTrivia(token string) bool {
	return strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") || strings.Trim(token, " \t\n\r\v\f\ufeff") == ""
}

func sqliteWord(rest *string) string {
	for *rest != "" {
		token := sqliteToken.FindString(*rest)
		*rest = (*rest)[len(token):]
		if !sqliteTrivia(token) {
			return strings.ToUpper(token)
		}
	}
	return ""
}

// SQLite accepts ROLLBACK [TRANSACTION [name]] TO [SAVEPOINT] name.
// Look ahead only within this statement. A quoted "TO" can be a name.
func rollbackTo(rest string) bool {
	word := sqliteWord(&rest)
	if word == "TRANSACTION" {
		word = sqliteWord(&rest)
		if word != "" && word != ";" && word != "TO" {
			word = sqliteWord(&rest)
		}
	}
	return word == "TO"
}

func (c change) validateSQLite() error {
	if c.rebuild && c.outsideTx {
		return errors.New("sqlite-rebuild requires a transaction")
	}
	empty := errors.New("empty up migration")
	if c.down {
		empty = ErrIrreversible
	}
	if err := validateSQLiteScript(c.sql, empty, c.outsideTx); err != nil {
		return err
	}
	if !c.rebuild && !c.outsideTx && disablesForeignKeys(c.sql) {
		return errors.New(`PRAGMA foreign_keys does nothing in a transaction, so dropping a table can delete the rows that refer to it. Start this direction with "---- grail: sqlite-rebuild ----" instead`)
	}
	return nil
}

// disablesForeignKeys finds SQLite's own recipe for rebuilding a table. SQLite ignores
// the pragma inside the runner's transaction and reports no error.
func disablesForeignKeys(rest string) bool {
	var words []string
	for word := sqliteWord(&rest); word != ""; word = sqliteWord(&rest) {
		if word != ";" {
			if len(words) < 6 {
				words = append(words, strings.Trim(word, "'\"`[]"))
			}
			continue
		}
		if turnsKeysOff(words) {
			return true
		}
		words = words[:0]
	}
	return turnsKeysOff(words)
}

func turnsKeysOff(words []string) bool {
	if len(words) > 3 && words[2] == "." { // After a schema's name.
		words = slices.Delete(words, 1, 3)
	}
	return len(words) > 3 && words[0] == "PRAGMA" && words[1] == "FOREIGN_KEYS" &&
		slices.Contains([]string{"OFF", "NO", "FALSE", "0"}, words[3])
}

func transactionControl(word, rest string, outsideTx bool) bool {
	switch word {
	case "SAVEPOINT", "RELEASE":
		return outsideTx
	case "BEGIN", "COMMIT":
		return true
	case "ROLLBACK":
		return outsideTx || !rollbackTo(rest)
	}
	return false
}

func validateSQLiteScript(rest string, empty error, outsideTx bool) error {
	if strings.ContainsRune(rest, 0) {
		return errors.New("NUL in SQLite script")
	}
	var seen, trigger bool
	var prefix string

	for word := sqliteWord(&rest); word != ""; word = sqliteWord(&rest) {
		if word == ";" {
			prefix = ""
			continue
		}
		seen = true
		switch prefix {
		case "":
			switch {
			case word == "END":
				if !trigger {
					return errors.New("migration cannot end the runner transaction")
				}
				trigger = false
			case transactionControl(word, rest, outsideTx):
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
		return empty
	}
	return nil
}
