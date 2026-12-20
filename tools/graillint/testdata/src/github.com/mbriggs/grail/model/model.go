package model

type Errors[T any] struct{}

func (Errors[T]) Error() string { return "" }
