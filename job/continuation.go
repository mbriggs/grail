//go:build !grail_sqlite

package job

// ResumePolicy enables sequential steps. Zero MaxResumptions is unlimited.
// A nil Wait uses five seconds. Use Fixed(0,0) to continue immediately.
type ResumePolicy[T any] struct {
	Wait           Delay
	Priority       *int32
	Queue          Queue[T]
	MaxResumptions int
	// External handlers normally resume after an error if they made progress.
	// Transactional handlers always roll back errors, including cursor changes.
	DisableResumeOnError bool
}
