package record

import (
	"reflect"
	"time"

	engine "github.com/mbriggs/grail/record/internal/core"
)

type Writable[T, V any] = engine.Writable[T, V]
type Nullable[T, V any] = engine.Nullable[T, V]
type Diff[T any] = engine.Diff[T]

func DateField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return engine.DateField(field)
}

func WallTimeField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return engine.WallTimeField(field)
}

func Compare[T, V any](d *Diff[T], field Writable[T, V], before, after V) {
	engine.Compare(reflect.DeepEqual, d, field, before, after)
}

func CompareNullable[T, V any](d *Diff[T], field Nullable[T, V], before, after *V) {
	engine.CompareNullable(reflect.DeepEqual, d, field, before, after)
}

func AppendChange[T, V any](fields *Row[T], field Writable[T, V], before, after V, required bool) {
	engine.AppendChange(reflect.DeepEqual, fields, field, before, after, required)
}

func AppendNullableChange[T, V any](fields *Row[T], field Nullable[T, V], before, after *V) {
	engine.AppendNullableChange(reflect.DeepEqual, fields, field, before, after)
}
