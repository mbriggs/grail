package model

type Errors[T any] struct{}

func (Errors[T]) Error() string { return "" }

func (Errors[T]) Err() error                    { return nil }
func (Errors[T]) Len() int                      { return 0 }
func (*Errors[T]) AddBase(code, message string) {}
