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

// sqliteStatements returns the first words of each statement, without quotes, and a later
// REFERENCES.
func sqliteStatements(rest string) [][]string {
	const most = 9 // ALTER TABLE main . old RENAME TO new, and one more.
	var all [][]string
	var words []string
	for word := sqliteWord(&rest); word != ""; word = sqliteWord(&rest) {
		if word == ";" {
			all, words = append(all, words), nil
		} else if len(words) < most || word == "REFERENCES" && words[len(words)-1] != word {
			words = append(words, unquoted(word))
		}
	}
	return append(all, words)
}

func unquoted(word string) string {
	switch quote := word[:1]; quote {
	case "'", `"`, "`":
		return strings.ReplaceAll(strings.TrimSuffix(word[1:], quote), quote+quote, quote)
	case "[":
		return strings.TrimSuffix(word[1:], "]")
	}
	return word
}

// disablesForeignKeys finds SQLite's own recipe for rebuilding a table. SQLite ignores
// the pragma inside the runner's transaction and reports no error.
func disablesForeignKeys(script string) bool {
	return slices.ContainsFunc(sqliteStatements(script), func(words []string) bool {
		words = withoutSchema(words, 1)
		return len(words) > 3 && words[0] == "PRAGMA" && words[1] == "FOREIGN_KEYS" &&
			slices.Contains([]string{"OFF", "NO", "FALSE", "0"}, words[3])
	})
}

// withoutSchema removes "main ." from before the name at an index.
func withoutSchema(words []string, name int) []string {
	if len(words) > name+2 && words[name+1] == "." {
		return slices.Delete(slices.Clone(words), name, name+2)
	}
	return words
}

// tableChanges follows the tables that a script drops and renames, in upper case.
type tableChanges struct {
	drops     []tableDrop
	renamed   []string          // Every name that a rename gave.
	origin    map[string]string // The name before the script, or "" for a new or missing table.
	live      map[string]bool   // Whether a name that the script touched has a table.
	refers    bool              // Whether a new table or column may refer to another table.
	uncertain bool              // A rollback can bring any of them back.
	run       int               // How many of the last drops had no other statement between them.
}

type tableDrop struct {
	before string   // Its name before the script.
	name   string   // Its name when it was dropped.
	safe   bool     // Whether tables in gone can't have a replacement that refers to this one.
	gone   []string // Tables dropped before it or directly after it, as named before the script.
}

func followTables(script string) tableChanges {
	c := tableChanges{origin: make(map[string]string), live: make(map[string]bool)}
	for _, words := range sqliteStatements(script) {
		if len(words) == 0 {
			continue
		}
		if words[0] != "DROP" {
			c.run = 0 // It could copy what the drop left of another table.
		}
		if words[0] == "ROLLBACK" {
			c.uncertain = true
		}
		if len(words) > 2 && words[1] == "TABLE" {
			c.follow(words)
		}
	}
	return c
}

func (c *tableChanges) follow(words []string) {
	c.refers = c.refers || slices.Contains(words[3:], "REFERENCES")
	optional := words[2] == "IF" // IF EXISTS, or IF NOT EXISTS.
	if skip := map[string]int{"DROP": 2, "CREATE": 3}[words[0]]; optional && len(words) > 2+skip {
		words = slices.Delete(slices.Clone(words), 2, 2+skip)
	}
	words = withoutSchema(words, 2)
	name := words[2]
	switch words[0] {
	case "CREATE":
		if !optional { // It may have been there already.
			c.origin[name] = ""
		}
		c.live[name] = true
	case "DROP":
		c.drop(name)
	case "ALTER":
		if len(words) > 5 && words[3] == "RENAME" && words[4] == "TO" {
			c.origin[words[5]], c.origin[name] = c.before(name), ""
			c.live[words[5]], c.live[name] = true, false
			c.renamed = append(c.renamed, words[5])
		}
	}
}

func (c *tableChanges) drop(name string) {
	if before := c.before(name); before != "" || c.uncertain {
		d := tableDrop{before: before, name: name, safe: !c.refers}
		for _, earlier := range c.drops {
			if !c.live[earlier.before] && !c.live[earlier.name] {
				d.gone = append(d.gone, earlier.before)
			}
		}
		for i := len(c.drops) - c.run; i < len(c.drops); i++ {
			c.drops[i].gone = append(c.drops[i].gone, before)
		}
		c.drops = append(c.drops, d)
		c.run++
	}
	c.origin[name], c.live[name] = "", false
}

func (c *tableChanges) before(name string) string {
	if before, ok := c.origin[name]; ok {
		return before
	}
	return name
}

// takes reports whether dropping the parent could change rows of the child.
func (c *tableChanges) takes(child, parent string) bool {
	child, parent = strings.ToUpper(child), strings.ToUpper(parent)
	if c.uncertain {
		return len(c.drops) > 0
	}
	i := slices.IndexFunc(c.drops, func(d tableDrop) bool { return d.before == parent })
	return i >= 0 && !(c.drops[i].safe && (child == parent || slices.Contains(c.drops[i].gone, child)))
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
