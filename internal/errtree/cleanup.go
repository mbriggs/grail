package errtree

import "errors"

// Append keeps a single error's identity and preserves both causes if
// cleanup fails after the operation failed.
func Append(result *error, cleanup error) {
	if cleanup == nil {
		return
	}
	if *result == nil {
		*result = cleanup
		return
	}
	*result = errors.Join(*result, cleanup)
}
