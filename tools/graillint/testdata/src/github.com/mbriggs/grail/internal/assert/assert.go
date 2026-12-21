package assert

type Violation struct{ Msg string }

func Rethrow(any)                      {}
func That(bool, string)                {}
func Equal[T comparable](T, T, string) {}
func NotNil(any, string)               {}
