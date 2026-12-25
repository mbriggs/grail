package pgzone

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestZone(t *testing.T) {
	const base = "postgres://sh%40p@db.test:5433/shop?"
	for query, want := range map[string]string{
		"":                                   "UTC",
		"sslmode=disable":                    "UTC",
		"TimeZone=Asia/Tokyo":                "",
		"timezone=Asia/Tokyo":                "Asia/Tokyo",
		"options=-c%20TimeZone%3DAsia/Tokyo": "",
		"options=-c%20work_mem%3D8MB":        "UTC",
	} {
		config, err := pgx.ParseConfig(base + query)
		if err != nil {
			t.Fatal(err)
		}
		if UTC(config.RuntimeParams); config.RuntimeParams["timezone"] != want {
			t.Errorf("%s: %v", query, config.RuntimeParams)
		}
	}
}
