package web

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/failurehook"
	"github.com/mbriggs/grail/report"
)

const requestSource = "application.action_dispatch"

// The innermost mux may match a copy of the middleware request. Preserve
// its pattern even when a controller filter derives another request.
type panicContextKey struct{}

func rememberPanicContext(original, current *http.Request) {
	if slot, ok := original.Context().Value(panicContextKey{}).(*atomic.Pointer[http.Request]); ok {
		if current != nil && current != original {
			original = original.WithContext(current.Context())
		}
		slot.Store(original)
	}
}

// ReportErrors scopes reporting to a request. Place it directly around the
// mux so panics include the matched route. Leave response ownership and
// optional interfaces (including Hijacker and Flusher) to the next handler.
func ReportErrors(next http.Handler) http.Handler {
	return reportErrors(next, nil)
}

func reportErrors(next http.Handler, getenv func(string) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if getenv != nil {
			r = r.WithContext(report.WithEnvironment(r.Context(), getenv))
		}
		// Let the outer boundary report once, using the innermost mux request.
		if current, ok := r.Context().Value(panicContextKey{}).(*atomic.Pointer[http.Request]); ok {
			previous := current.Swap(r)
			next.ServeHTTP(w, r)
			current.Store(previous)
			return
		}
		var slot atomic.Pointer[http.Request]
		ctx := report.Scope(requestReports(r.Context()))
		r = r.WithContext(context.WithValue(ctx, panicContextKey{}, &slot))
		defer func() {
			raised := recover()
			if raised == nil {
				return
			}
			v, stack, err := panicked(raised)
			if errtree.Exact(err, http.ErrAbortHandler) {
				panic(raised)
			}
			if matched := slot.Load(); matched != nil {
				r = matched
			}
			reportFrom(r, nil, err, stack)
			sendPanic(w, r, v, stack)
			panic(raised)
		}()
		next.ServeHTTP(w, r)
	})
}

func panicked(raised any) (v any, stack []byte, err error) {
	v = raised
	if p, again := raised.(*report.Panic); again && p != nil { // It began on another goroutine.
		v, stack = p.Value, p.Stack
	}
	err, ok := v.(error)
	if !ok {
		err = fmt.Errorf("web: panic of type %T", v)
	}
	return v, stack, err
}

// The development page and webtest both show a panic better if it reaches them.
func answersPanics(r *http.Request) bool {
	return !deverror.Wanted(r.Context()) && !failurehook.Installed(r.Context())
}

// panicPage reports a panic and answers with the error page. It doesn't raise the panic
// again, since net/http would then drop the page on HTTP/2. Nothing may have been sent yet.
func panicPage(w http.ResponseWriter, r, current *http.Request, raised any) {
	_, stack, err := panicked(raised)
	if errtree.Exact(err, http.ErrAbortHandler) {
		panic(raised)
	}
	reportFrom(r, current, err, stack)
	writeFailure(w, r)
}

func attachCause(w http.ResponseWriter, r *http.Request, title string, err error) {
	if err == nil || !deverror.Wanted(r.Context()) {
		return
	}
	d := deverror.Detail{Title: title, Message: errorText(err), Route: r.Pattern, RequestID: RequestID(r.Context())}
	if d.Stack = failureStack(string(debug.Stack())); d.Stack == "" {
		// The app may have recovered from that one and failed later.
		if by, from := deverror.Returned(r.Context()); from != nil && holds(err, from) {
			d.ReturnedBy = by
		}
	}
	d.Causes, d.MoreCauses = causesOf(err)
	deverror.Attach(r.Context(), w, d)
}

// forgetReturn starts a call to one of the app's functions. The app may have
// recovered from an earlier error, and this call could return the same value.
func forgetReturn(r *http.Request) {
	if r != nil {
		deverror.SetReturned(r.Context(), nil, "")
	}
}

// noteReturn tells the development server which of the app's functions an error
// came from. Each helper that calls one does this, so the innermost is known
// even when several wrap it. Call forgetReturn first.
func noteReturn(r *http.Request, err error, fn any) {
	if err == nil {
		forgetReturn(r)
		return
	}
	if r == nil || !deverror.Wanted(r.Context()) {
		return
	}
	if _, last := deverror.Returned(r.Context()); last != nil && errtree.Exact(last, err) {
		return
	}
	// Grail's own wrappers aren't where to look.
	if name := funcName(fn); name != "" && !strings.HasPrefix(name, packageName+".") {
		deverror.SetReturned(r.Context(), err, name)
	}
}

// holds reports whether one error is, or is inside, another.
func holds(err, inner error) bool {
	all, _, _ := errtree.Inspect(err)
	return errtree.Exact(err, inner) || slices.ContainsFunc(all, func(e error) bool { return errtree.Exact(e, inner) })
}

// failureStack drops the calls inside Failure from a trace, so it starts where
// the app reported the error. It returns nothing if the app didn't.
func failureStack(stack string) string {
	head, _, _ := strings.Cut(stack, "\n")
	_, rest, ok := strings.Cut(stack, "\n"+packageName+".Failure(")
	if !ok {
		return ""
	}
	_, rest, _ = strings.Cut(rest, "\n") // The rest of the call.
	_, rest, _ = strings.Cut(rest, "\n") // Its file and line.
	return head + "\n" + rest
}

// sendPanic gives the development server the cause before net/http drops the
// connection. If the response has started, flushing it here could make a
// broken response look complete, so leave it alone.
func sendPanic(w http.ResponseWriter, r *http.Request, v any, stack []byte) {
	if !deverror.Wanted(r.Context()) {
		return
	}
	if len(stack) == 0 {
		stack = debug.Stack()
	}
	d := deverror.Detail{
		Title: "Panic", Message: fmt.Sprint(v), Stack: string(stack),
		Route: r.Pattern, RequestID: RequestID(r.Context()),
	}
	if err, ok := v.(error); ok {
		d.Causes, d.MoreCauses = causesOf(err)
	}
	deverror.Attach(r.Context(), w, d)
	// These described the response that the panic interrupted.
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	// The connection closes either way. A failed flush loses only the cause.
	_ = http.NewResponseController(w).Flush()
}

// Only the dispatcher supplies a matched route pattern. Other sources may
// use a field called "route" for a concrete URL containing private tokens.
func logRequest(ctx context.Context, e report.Event) {
	var fields []string
	if e.Source == requestSource {
		fields = append(fields, "route")
	}
	if id := RequestID(ctx); id != "" && e.Fields["request_id"] == id {
		fields = append(fields, "request_id")
	}
	report.Log(nil, fields...)(ctx, e)
}

// An error tracker doesn't replace the log. An application's own "log" does.
func requestReports(ctx context.Context) context.Context {
	return report.WithDefaultSubscriber(ctx, "log", logRequest)
}

func reportRequest(r, current *http.Request, err error) { reportFrom(r, current, err, nil) }

// reportFrom takes the stack of an error that happened on another goroutine.
func reportFrom(r, current *http.Request, err error, stack []byte) {
	if current == nil {
		current = r
	}
	ctx := requestReports(context.WithoutCancel(current.Context()))
	failurehook.Notify(ctx, err)
	// A concrete URL may contain a private invitation or reset token.
	report.Send(ctx, err, report.Options{Source: requestSource, Unhandled: true, Stack: stack, Fields: report.Fields{"route": r.Pattern}})
}
