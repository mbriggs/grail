package errtree

import "testing"

type methodCode uint16

func (m methodCode) ExtendedCode() uint16 { return uint16(m) }
func (methodCode) Error() string          { return "sqlite3: constraint failed: unique" }

type fieldCode struct{ ExtendedCode int }

func (fieldCode) Error() string { return "unique" }

func TestExtendedCodes(t *testing.T) {
	for driver, err := range map[string]error{"github.com/ncruces/go-sqlite3": methodCode(2067), "github.com/mattn/go-sqlite3": fieldCode{2067}} {
		if driverCode(driver, err) != 2067 || driverCode("unknown", err) != 0 || SQLiteConstraint(err, 2067, "unique") {
			t.Error(driver)
		}
	}
}
