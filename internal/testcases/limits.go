package testcases

type sample struct {
	goroutines, files    int
	heap, committed, rss uint64
}

func (s sample) exceeded(base sample) string {
	switch {
	case s.goroutines > base.goroutines+5:
		return "goroutines"
	case s.files > base.files+6:
		return "descriptors"
	case s.heap > base.heap+32<<20:
		return "live heap"
	case s.committed > base.committed+256<<20:
		return "Go runtime memory"
	case s.rss > base.rss+256<<20:
		return "resident memory"
	}
	return ""
}
