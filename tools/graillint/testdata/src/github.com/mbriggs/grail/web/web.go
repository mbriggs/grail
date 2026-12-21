package web

func RecordForm[T, I any](name string)      {}
func ChildRecordForm[T, I any](name string) {}

type Controller struct{}

func (*Controller) RevalidatePublic()      {}
func (*Controller) setRequest()            {}
func (*Controller) ReturnTo(string) string { return "/" }
func (*Controller) BackPath(string) string { return "/" }

type Form[T any] struct{ Action string }

type FormProtection struct {
	MaxBytes          int64
	MaxMultipartBytes int64
}

func PublicCache(any)                 {}
func LocalPath(target string) bool    { return false }
func Token(r any) string              { return "" }
func Paths(segments ...string) string { return "/" }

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
