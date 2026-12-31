package web

func RecordForm[T, I any](name string)      {}
func ChildRecordForm[T, I any](name string) {}

type Controller struct{}

func (*Controller) RevalidatePublic()      {}
func (*Controller) RedirectToLogin()       {}
func (*Controller) setRequest()            {}
func (*Controller) ReturnTo(string) string { return "/" }
func (*Controller) BackPath(string) string { return "/" }

type Form[T any] struct{ Action string }

type FormProtection struct {
	MaxBytes          int64
	MaxMultipartBytes int64
}

type PublicCache struct{ MaxAge int }

func (PublicCache) Bytes(data []byte) {}
func (PublicCache) Serve(data []byte) {}

func LocalPath(target string) bool    { return false }
func Token(r any) string              { return "" }
func Paths(segments ...string) string { return "/" }

type Custom[P any] = map[string]func(P)
type Methods[P any] struct {
	Show                       func(P)
	Member, Collection, Custom Custom[P]
}
type Filter[P any] struct {
	Before       func(P)
	Around       func(P, func())
	Name, Skip   string
	Only, Except []string
}
type Filters[P any] []Filter[P]

type ViewBinding interface{ binding() }
type PageAction[P, D any] struct{ action func(P) D }

func (PageAction[P, D]) binding() {}
func (PageAction[P, D]) Run(P)    {}

func Page[P, D any](name string, action func(P) D) PageAction[P, D] {
	return PageAction[P, D]{action}
}
func LoadViews(entries ...ViewBinding) {}
