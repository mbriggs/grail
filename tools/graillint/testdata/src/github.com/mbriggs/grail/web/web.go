package web

func RecordForm[T, I any](name string)      {}
func ChildRecordForm[T, I any](name string) {}

type Controller struct{}

func (*Controller) setRequest() {}

type Custom[P any] = map[string]func(P)
type Methods[P any] struct {
	Show   func(P)
	Custom Custom[P]
}
type Filter[P any] struct {
	Name, Skip   string
	Only, Except []string
}
type Filters[P any] []Filter[P]

func BindPages[P any](a, b, c, d any, m Methods[P]) {}
