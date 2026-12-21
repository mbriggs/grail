package record

import (
	"database/sql"
	"errors"
)

// RowTo decodes one column for Collect. Use RowTo[*string] for nullable
// text and RowTo[[]byte] for binary data that survives the next scan.
func RowTo[T any](row Scanner) (T, error) {
	var value T
	switch any(&value).(type) {
	case *sql.RawBytes, **sql.RawBytes:
		return value, errors.New("record: use []byte instead of sql.RawBytes")
	}
	err := row.Scan(&value)
	return value, err
}
