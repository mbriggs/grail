package cache

import a "github.com/mbriggs/grail/internal/assert"

func mutate() int { return 1 }
func claims(input string, v []int) {
	const msg = "size"
	a.That(len(v) <= cap(v), msg)
	a.Equal[int](len(v), int(1), "length")
	a.NotNil(v, input)              // want "engine-assert-message"
	a.Equal(1, mutate(), "length")  // want "engine-assert-purity"
	a.That(mutate() > 0, "size")    // want "engine-assert-purity"
	a.That(true, "untrusted"+input) // want "engine-assert-message"
	for range v {
		a.NotNil(v, "slice") // want "engine-assert-purity"
		a.That(len(v) > 0, "nonempty")
	}
}
func guard() {
	defer func() {
		if v := recover(); v != nil {
			a.Rethrow(v)
		}
	}()
	defer func() { v := recover(); a.Rethrow(v) }()
	defer func() { a.Rethrow(recover()) }()
	defer func() {
		v := recover()
		if _, ok := v.(a.Violation); ok {
			panic(v)
		}
	}()
	defer func() {
		v := recover()
		if e, ok := v.(a.Violation); ok {
			panic(e)
		}
	}()
	defer func() {
		//grail:recover process reporter
		_ = recover()
	}()
	defer func() { _ = recover() }() // want "swallowed-violation"
	defer func() {
		if v := recover(); v != nil { // want "swallowed-violation"
			a.Rethrow(nil)
		}
	}()
	defer func() {
		v := recover() // want "swallowed-violation"
		if _, ok := v.(string); ok {
			println(v)
		}
	}()
}
