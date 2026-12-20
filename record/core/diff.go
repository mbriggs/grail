package core

import (
	"reflect"
	"time"

	"github.com/mbriggs/grail/record/internal/identity"
)

type Writable[T, V any] = identity.Writable[T, V]
type Nullable[T, V any] = identity.Nullable[T, V]
type Diff[T any] = identity.Diff[T]

func DateField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return identity.DateField(field)
}

func WallTimeField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return identity.WallTimeField(field)
}

func Compare[T, V any](d *Diff[T], field Writable[T, V], before, after V) {
	identity.Compare(reflect.DeepEqual, d, field, before, after)
}

func CompareNullable[T, V any](d *Diff[T], field Nullable[T, V], before, after *V) {
	identity.CompareNullable(reflect.DeepEqual, d, field, before, after)
}

func AppendChange[T, V any](fields *Row[T], field Writable[T, V], before, after V, required bool) {
	identity.AppendChange(reflect.DeepEqual, fields, field, before, after, required)
}

func AppendNullableChange[T, V any](fields *Row[T], field Nullable[T, V], before, after *V) {
	identity.AppendNullableChange(reflect.DeepEqual, fields, field, before, after)
}
