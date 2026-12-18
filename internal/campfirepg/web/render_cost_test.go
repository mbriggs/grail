package web

import (
	"fmt"
	"html/template"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
)

// Only the plain, editable timeline fixture. This baseline omits the
// branching for pagination, files and boosts. It must match the prior
// template byte for byte before measuring any of the renderers.
func directTimeline(p *page) string {
	var out strings.Builder
	out.Grow(len(p.Messages) * 512)
	fmt.Fprintf(&out, "\n<div id=\"timeline\" data-last=\"%d\" data-unread=\"false\">\n\n\n", p.Last)
	for _, m := range p.Messages {
		at := m.CreatedAt.UTC()
		fmt.Fprintf(&out, `
<article id="message-%d"  data-creator="%d" data-client-message-id="%s" data-created="%d">
<div><strong>%s</strong> <a class="permalink" href="/rooms/%d/@%d"><time datetime="%s">%s</time></a>
<details class="options" name="message"><summary>Actions</summary></details>
<a href="/rooms/%d/messages/%d/edit">Edit</a></div>
<div class="prose">%s</div>


</article>

`, m.ID, m.CreatorID, template.HTMLEscapeString(m.ClientMessageID), at.UnixMicro(),
			template.HTMLEscapeString(m.Creator.Name), m.RoomID, m.ID, at.Format("2006-01-02T15:04:05Z"), at.Format("Jan 2 · 15:04 UTC"),
			m.RoomID, m.ID, p.Images.bodyMarkup(m))
	}
	out.WriteString("\n\n</div>")
	return out.String()
}

func BenchmarkTimelineRender(b *testing.B) {
	p := timelineFixture(chat.PageSize)
	p.Last = chat.PageSize
	for i := range p.Messages {
		p.Messages[i].ClientMessageID = fmt.Sprintf(`client-"%d"&`, i)
	}
	standard := func(b *testing.B) string {
		var out strings.Builder
		if err := oldMessages.ExecuteTemplate(&out, "timeline", priorPage{p}); err != nil {
			b.Fatal(err)
		}
		return out.String()
	}
	typed := func(b *testing.B) string {
		body, err := p.Timeline()
		if err != nil {
			b.Fatal(err)
		}
		return string(body)
	}
	want := standard(b)
	for _, tc := range []struct {
		name   string
		render func(*testing.B) string
	}{
		{"direct", func(*testing.B) string { return directTimeline(p) }}, {"standard", standard}, {"typed", typed},
	} {
		if got := tc.render(b); got != want {
			b.Fatalf("%s differs from standard template (%d vs %d bytes)", tc.name, len(got), len(want))
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(want)))
			for b.Loop() {
				if tc.render(b) != want {
					b.Fatal("timeline changed")
				}
			}
		})
	}
}

// Eight closed-loop clients share the application's LRU. Give each
// cold render unique card revisions without changing the expected HTML.
// Use -benchtime=2048x to compare retained heap at equal request counts.
func BenchmarkRoomLoad(b *testing.B) {
	const workers = 8
	for _, mode := range []string{"warm", "cold"} {
		b.Run(mode, func(b *testing.B) {
			fragments.Clear()
			b.Cleanup(fragments.Clear)
			p := roomFixture(chat.PageSize)
			owner := p.Viewer
			for i := range p.Messages {
				p.Messages[i].Creator = &owner
			}
			p.Viewer = chat.User{ID: 8}
			want, err := p.roomHTML(p.Token)
			if err != nil {
				b.Fatal(err)
			}
			if mode == "cold" {
				fragments.Clear()
			}
			times := make([]time.Duration, b.N)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			b.ReportAllocs()
			b.ResetTimer()
			var wg sync.WaitGroup
			for worker := range workers {
				wg.Go(func() {
					local := *p
					local.Messages = slices.Clone(p.Messages)
					for i := worker; i < b.N; i += workers {
						if mode == "cold" {
							for j := range local.Messages {
								local.Messages[j].UpdatedAt = time.Unix(int64(i+1), 0)
							}
						}
						start := time.Now()
						got, err := local.roomHTML(local.Token)
						times[i] = time.Since(start)
						if err != nil || got != want {
							b.Errorf("room changed at %d: %v", i, err)
							return
						}
					}
				})
			}
			wg.Wait()
			b.StopTimer()
			runtime.GC()
			runtime.ReadMemStats(&after)
			slices.Sort(times)
			b.ReportMetric(float64(times[(b.N-1)/2].Nanoseconds())/1000, "us/p50")
			b.ReportMetric(float64(times[(b.N*99-1)/100].Nanoseconds())/1000, "us/p99")
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "rooms/s")
			b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/1048576, "MiB-delta")
		})
	}
}
