package closures

var Pending = func(v bool) bool {
	if v {
		return true
	}
	return false
}

func Build() func() bool {
	return func() bool {
		never := func() bool { return false }
		if Pending == nil {
			return never()
		}
		return true
	}
}

func Pair() (func() int, func() int) {
	return func() int { return 1 }, func() int { return 2 }
}
