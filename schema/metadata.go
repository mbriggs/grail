// Package schema describes relational catalog metadata independently of Go naming
// and type choices. All names are unquoted database identifiers.
package schema

// Engine identifies the catalog that supplied native declarations.
type Engine string

const (
	PostgreSQL Engine = "postgresql"
	SQLite     Engine = "sqlite"
)

// Table describes a table, partitioned parent, view or materialized view. PrimaryKey is in key order.
type Table struct {
	Engine                Engine `json:",omitempty"`
	Schema, Name, Comment string
	Kind                  string
	Definition            string `json:",omitempty"`
	WithoutRowID          bool   `json:",omitempty"`
	Strict                bool   `json:",omitempty"`
	Functions             []Function
	Columns               []Column
	PrimaryKey            []string
	ForeignKeys           []ForeignKey
	Indexes               []Index
	Checks                []Check
}

// Column keeps the declared SQL type (including modifiers) and the resolved
// scalar type used for domains and array elements. Expressions are SQL text.
type Column struct {
	Name, SQLType                            string
	DomainBase                               string // Resolved SQL declaration for a scalar domain column, including modifiers.
	DeclaredTypeSchema, DeclaredType         string
	Sequence                                 string
	TypeSchema, Type                         string
	TypeExtension                            string `json:",omitempty"` // PostgreSQL extension owning the resolved scalar type.
	Nullable, Array                          bool
	EnumValues                               []string
	Default, Identity, Generated, Expression string
	Comment                                  string
}

// ForeignKey pairs Columns[i] with ReferencedColumns[i], including composite keys.
type ForeignKey struct {
	Name                                     string
	Columns                                  []string
	ReferencedSchema, ReferencedTable        string
	ReferencedColumns                        []string
	OnUpdate, OnDelete                       string
	Deferrable, InitiallyDeferred, Validated bool
}

// Index lists expressions in key order in Keys and excludes INCLUDE columns.
type Index struct {
	Name, Method           string
	Primary, Unique, Valid bool
	Partial                bool     `json:",omitempty"`
	Collations             []string `json:",omitempty"`
	NonstandardOrder       bool     `json:",omitempty"`
	// PostgreSQL index equality may differ from a plain column comparison.
	NonstandardEquality bool `json:",omitempty"`
	Keys                []string
	// Columns lists underlying key column names, with an empty entry for each expression.
	Columns               []string
	Predicate, Definition string
	// A unique arbiter is either a PostgreSQL constraint or the native
	// inference clause, including parentheses and any partial predicate.
	Constraint     string `json:",omitempty"`
	Deferrable     bool   `json:",omitempty"`
	ConflictTarget string `json:",omitempty"`
}

// Check describes a named PostgreSQL check constraint.
type Check struct {
	Name, Expression string
	Validated        bool
	// Columns lists referenced attributes in catalog order. An empty name
	// represents a whole-row reference (attribute zero in pg_constraint).
	Columns []string `json:",omitempty"`
}

// Function returns SETOF its owning Table. Arguments are in call order.
type Function struct {
	Name      string
	Arguments []Column
}
