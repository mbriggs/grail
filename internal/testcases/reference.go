package testcases

import (
	"os"
	"testing"
)

// Reference records which live dependency this test exercised. The
// verifier accepts only known missing dependencies, and none in CI's
// live run. An ordinary log line can never opt a test out.
func Reference(t *testing.T, variable string) string {
	t.Helper()
	path := os.Getenv(variable)
	if path == "" {
		t.Attr("grail.missing", variable)
		t.Skipf("set %s to run this comparison", variable)
	}
	t.Attr("grail.reference", variable)
	return path
}
