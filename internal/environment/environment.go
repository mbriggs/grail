// Package environment knows the values of GRAIL_ENV.
package environment

import "fmt"

// Check refuses a name that Grail doesn't know, so that a typo can't turn off
// what production needs. An empty name is allowed.
func Check(name string) error {
	switch name {
	case "", "development", "test", "staging", "production":
		return nil
	}
	return fmt.Errorf("unknown GRAIL_ENV %q, use development, test, staging or production", name)
}

// Protected reports whether other people reach the server.
func Protected(name string) bool { return name == "staging" || name == "production" }
