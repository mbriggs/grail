package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mbriggs/grail/report"
)

const requestSource = "application.action_dispatch"

// ReportErrors scopes reporting to a request. Place it directly around the
// mux so panics include the matched route. Leave response ownership and
// optional interfaces (including Hijacker and Flusher) to the next handler.
func ReportErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(report.Scope(requestReports(r.Context())))
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			err, ok := v.(error)
			if !ok {
				err = fmt.Errorf("web: panic of type %T", v)
			}
			reportRequest(r, err)
			panic(v)
		}()
		next.ServeHTTP(w, r)
	})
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

func reportRequest(r *http.Request, err error) {
	ctx := requestReports(context.WithoutCancel(r.Context()))
	// A concrete URL may contain a private invitation or reset token.
	report.Send(ctx, err, report.Options{Source: requestSource, Unhandled: true, Fields: report.Fields{"route": r.Pattern}})
}
