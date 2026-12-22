package sqlite

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

// Preserve the first committed byte. A renderer cannot replace it with an
// error page if delivery to the client fails partway through the response.
type interruptedResponse struct {
	http.ResponseWriter
	writes int
}

func (c *interruptedResponse) Write(p []byte) (int, error) {
	c.writes++
	if len(p) == 0 {
		return 0, nil
	}
	n, err := c.ResponseWriter.Write(p[:1])
	if err != nil {
		return n, err
	}
	return n, io.ErrShortWrite
}

func TestInterruptedResponses(t *testing.T) {
	g, _ := galleryShop(t)
	labels, err := OpenLabels(t.Context(), filepath.Join(t.TempDir(), "labels.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels)
	user := func(*http.Request, int64) string { return "staff" }
	gallery, err := g.UploadForm(make([]byte, 32), user)
	if err != nil {
		t.Fatal(err)
	}
	photos, err := g.Photos.Editor(make([]byte, 32), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		app          http.Handler
		path, source string
	}{
		{photos, "/products/1/photo", "application.action_dispatch"},
		{gallery, galleryPath, "application.action_dispatch"},
		{gallery, "/assets/gallery.js", "gallery.script"},
		{Stock{}.Locations(g.DB), locationPath, "application.action_dispatch"},
		{LabelSheet(g.DB, labels), "/labels?id=1", "inventory.labels"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "delivery", func(_ context.Context, e report.Event) { events = append(events, e) })
			rec := httptest.NewRecorder()
			w := &interruptedResponse{ResponseWriter: rec}
			req := httptest.NewRequestWithContext(ctx, "GET", tc.path, nil)
			tc.app.ServeHTTP(w, req)
			if rec.Code != 200 || w.writes != 1 || rec.Body.Len() != 1 {
				t.Errorf("status %d, %d writes, %d bytes", rec.Code, w.writes, rec.Body.Len())
			}
			if len(events) != 1 || events[0].Handled || events[0].Source != tc.source || !errors.Is(events[0].Err, io.ErrShortWrite) {
				t.Errorf("delivery reports %+v", events)
			}
		})
	}
}
