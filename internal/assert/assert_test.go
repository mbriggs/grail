package assert

import "testing"

func TestInvariants(t *testing.T) {
	Rethrow(nil)
	Rethrow("ordinary panic")
	That(true, "ok")
	Equal("a", "a", "ok")
	NotNil(0, "ok")
	NotNil([]int{}, "ok")
	for _, fail := range []func(){
		func() { Rethrow(Violation{Msg: "broken"}) },
		func() { That(false, "broken") },
		func() { Equal(1, 2, "broken") },
		func() { NotNil(nil, "broken") },
		func() { NotNil((*int)(nil), "broken") },
		func() { NotNil([]string(nil), "broken") },
	} {
		func() {
			defer func() {
				v, ok := recover().(Violation)
				if !ok || v.Error() != "broken" {
					t.Fatalf("expected Violation, got %#v", v)
				}
			}()
			fail()
		}()
	}
}
