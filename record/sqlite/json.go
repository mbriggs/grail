package sqlite

import (
	"database/sql/driver"
	"encoding/json/v2"
)

// JSON snapshots v as one SQLite TEXT argument using encoding/json/v2.
// Use it with json_each(?) to bind a list without expanding placeholders.
// Encoding errors surface when database/sql binds the argument.
func JSON(v any) driver.Valuer {
	data, err := json.Marshal(v)
	return jsonArgument{text: string(data), err: err}
}

type jsonArgument struct {
	err  error
	text string
}

func (a jsonArgument) Value() (driver.Value, error) {
	if a.err != nil {
		return nil, a.err
	}
	return a.text, nil
}
