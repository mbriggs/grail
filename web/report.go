package web

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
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
			v := recover()
			if v == nil {
				return
			}
			err, ok := v.(error)
			if errtree.Exact(err, http.ErrAbortHandler) {
				panic(v)
			}
			if !ok {
				err = fmt.Errorf("web: panic of type %T", v)
			}
			if matched := slot.Load(); matched != nil {
				r = matched
			}
			reportRequest(r, nil, err)
			sendPanic(w, r, v)
			panic(v)
		}()
		next.ServeHTTP(w, r)
	})
}

func attachCause(w http.ResponseWriter, r *http.Request, title string, err error) {
	if err == nil || !deverror.Wanted(r.Context()) {
		return
	}
	deverror.Attach(r.Context(), w, deverror.Detail{Title: title, Message: err.Error(), Route: r.Pattern, RequestID: RequestID(r.Context())})
}

// sendPanic gives the development server the cause before net/http drops the
// connection. If the response has started, flushing it here could make a
// broken response look complete, so leave it alone.
func sendPanic(w http.ResponseWriter, r *http.Request, v any) {
	if !deverror.Wanted(r.Context()) {
		return
	}
	deverror.Attach(r.Context(), w, deverror.Detail{
		Title: "Panic", Message: fmt.Sprint(v), Stack: string(debug.Stack()),
		Route: r.Pattern, RequestID: RequestID(r.Context()),
	})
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

func requestReports(ctx context.Context) context.Context {
	if !report.Enabled(ctx) {
		ctx = report.WithSubscriber(ctx, "log", logRequest)
	}
	return ctx
}

func reportRequest(r, current *http.Request, err error) {
	if current == nil {
		current = r
	}
	ctx := requestReports(context.WithoutCancel(current.Context()))
	failurehook.Notify(ctx, err)
	// A concrete URL may contain a private invitation or reset token.
	report.Send(ctx, err, report.Options{Source: requestSource, Unhandled: true, Fields: report.Fields{"route": r.Pattern}})
}
