package view

import (
	"errors"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
)

type blockHelper struct {
	saved  func() (template.HTML, error)
	helper func() (template.HTML, error)
	body   func() (string, error)
}

func (h *blockHelper) Panel(yield func() (template.HTML, error)) (template.HTML, error) {
	h.saved = yield
	return h.helper()
}

func (h *blockHelper) Body() (string, error) { return h.body() }

func panelTemplate(t testing.TB) *Template {
	t.Helper()
	tpl, err := Compile("panel", `before{% view.Panel() do %}{{ view.Body() }}{% end %}after`, reflect.TypeFor[string](), reflect.TypeFor[*blockHelper]())
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

func TestCallbackLifetime(t *testing.T) {
	tpl := panelTemplate(t)
	for _, mode := range []string{"skipped", "twice", "failed", "panic"} {
		t.Run(mode, func(t *testing.T) {
			var calls int
			h := &blockHelper{body: func() (string, error) { calls++; return "<ok>", nil }}
			h.helper = func() (template.HTML, error) {
				switch mode {
				case "twice":
					a, _ := h.saved()
					b, _ := h.saved()
					return a + b, nil
				case "failed":
					return "", errFailed
				case "panic":
					panic("panel panic")
				}
				return "empty", nil
			}
			got, err := tpl.Render("private", h)
			switch mode {
			case "twice":
				if err != nil || got != "before&lt;ok&gt;&lt;ok&gt;after" || calls != 2 {
					t.Fatal(got, err, calls)
				}
			case "skipped":
				if err != nil || got != "beforeemptyafter" || calls != 0 {
					t.Fatal(got, err, calls)
				}
			default:
				if err == nil || got != "" || calls != 0 {
					t.Fatal(got, err, calls)
				}
			}
			before := calls
			if late, err := h.saved(); !errors.Is(err, errLifetime) || late != "" || calls != before {
				t.Fatalf("late yield returned %q, %v; body ran %d more times", late, err, calls-before)
			}
		})
	}
}

func BenchmarkCallback(b *testing.B) {
	tpl := panelTemplate(b)
	h := &blockHelper{body: func() (string, error) { return "<ok>", nil }}
	h.helper = func() (template.HTML, error) { return h.saved() }
	b.ReportAllocs()
	for b.Loop() {
		if _, err := tpl.Render("", h); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCallbackOverlap(t *testing.T) {
	tpl := panelTemplate(t)
	for _, mode := range []string{"reenter", "overlap", "return", "panic"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				h := new(blockHelper)
				calls := 0
				h.body = func() (string, error) {
					calls++
					if mode == "reenter" {
						if calls == 1 {
							_, _ = h.saved()
						}
					} else {
						close(entered)
						<-release
					}
					return "private", nil
				}
				h.helper = func() (template.HTML, error) {
					if mode == "reenter" {
						return h.saved()
					}
					done := make(chan struct{})
					go func() { defer close(done); _, _ = h.saved() }()
					<-entered
					switch mode {
					case "overlap":
						_, _ = h.saved()
						close(release)
						<-done
					case "panic":
						panic("panel panic")
					}
					return "ignored", nil
				}
				finished := make(chan error, 1)
				go func() {
					got, err := tpl.Render("private", h)
					if got != "" {
						t.Errorf("leaked %q", got)
					}
					finished <- err
				}()
				if mode == "return" || mode == "panic" {
					synctest.Wait()
					if len(finished) != 0 {
						t.Error("render escaped while its body was running")
					}
					close(release)
				}
				err := <-finished
				if (mode != "panic" && !errors.Is(err, errLifetime)) || calls != 1 {
					t.Fatal(err, calls)
				}
				if mode == "panic" && (err == nil || !strings.Contains(err.Error(), "panel panic")) {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestCallbackFirstFailure(t *testing.T) {
	tpl := panelTemplate(t)
	calls := 0
	h := &blockHelper{body: func() (string, error) { calls++; return "secret", errFailed }}
	h.helper = func() (template.HTML, error) {
		for range 2 {
			if _, err := h.saved(); !errors.Is(err, errFailed) {
				t.Error(err)
			}
		}
		return "ignored", errors.New("later")
	}
	if got, err := tpl.Render("", h); !errors.Is(err, errFailed) || got != "" || calls != 1 {
		t.Fatal(got, err, calls)
	}
}
