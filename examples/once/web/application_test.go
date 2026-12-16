package web_test

import (
	"database/sql"
	"net/http"
	"testing"
)

// The authentication generator supplies a real session for resource tests.
var resourceSession func(*testing.T, *sql.DB) *http.Cookie
