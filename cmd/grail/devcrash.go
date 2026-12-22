package main

import (
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// childExit is the result of one process. The first to stop takes the other
// down, so only its result says what went wrong.
type childExit struct {
	err    error
	output *outputTail // Set while reloading.
	first  bool
	worker bool
}

// outputTail keeps the end of what a process printed, which says why it
// stopped.
type outputTail struct {
	text []byte
	mu   sync.Mutex
}

// follow copies a process's stderr to the terminal and keeps the end of it.
// The process gets the pipe itself. If exec copied the output, a paused
// terminal would keep it from noticing that the process had stopped. While
// paused, the terminal still holds up a process that prints a lot, as usual.
func (o *outputTail) follow(cmd *exec.Cmd) (finish func()) {
	r, w, err := os.Pipe()
	if err != nil {
		return func() {} // The terminal still gets the output.
	}
	terminal := cmd.Stderr
	cmd.Stderr = w
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		// A failed write to the terminal must not block the app.
		_, _ = io.Copy(io.MultiWriter(o, terminal), r)
		_, _ = io.Copy(o, r)
		_ = r.Close()
	}()
	return func() {
		_ = w.Close()
		select {
		case <-copied:
		case <-time.After(time.Second):
			// A process the app started still has the pipe. Keep copying its
			// output, because closing the pipe could kill it.
		}
	}
}

func (o *outputTail) Write(p []byte) (int, error) {
	const limit = 64 << 10
	o.mu.Lock()
	defer o.mu.Unlock()
	o.text = append(o.text, p...)
	if extra := len(o.text) - limit; extra > 0 {
		o.text = append(o.text[:0], o.text[extra:]...)
	}
	return len(p), nil
}

func (o *outputTail) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.text)
}

// These start the failure text of a process that exited.
const (
	appStopped    = "The app stopped: "
	workerStopped = "The worker stopped: "
)

func crashText(exit childExit) string {
	prefix, name := appStopped, "app: "
	if exit.worker {
		prefix, name = workerStopped, "worker: "
	}
	return prefix + strings.TrimPrefix(exit.err.Error(), name) + "\n" + exit.output.String()
}

// escapes matches terminal colors.
var escapes = regexp.MustCompile("\x1b\\[[0-9;]*m")

// failureStatus describes a failed build, or an app or worker that built and
// stopped.
func failureStatus(failure string) buildStatus {
	who, title, panicked, prefix := "app", "App stopped", "Panic", appStopped
	if strings.HasPrefix(failure, workerStopped) {
		who, title, panicked, prefix = "worker", "Worker stopped", "Worker panic", workerStopped
	}
	text, crashed := strings.CutPrefix(failure, prefix)
	if !crashed {
		return buildStatus{Title: "Build failed", Detail: failure}
	}
	reason, output, _ := strings.Cut(text, "\n")
	output = escapes.ReplaceAllString(strings.ToValidUTF8(output, ""), "")
	// Go exits with 2 after a panic. For another status, one in the output is
	// an old one that the app survived.
	at, size := -1, 0
	for _, start := range []string{"panic: ", "fatal error: "} {
		if last := strings.LastIndex("\n"+output, "\n"+start); last > at {
			at, size = last, len(start)
		}
	}
	if at >= 0 && strings.HasSuffix(reason, "exit status 2") {
		if message, stack, ok := strings.Cut(output[at+size:], "\n\ngoroutine "); ok {
			return buildStatus{Title: panicked, Detail: strings.TrimSpace(message), Stack: "goroutine " + stack, Stopped: who}
		}
	}
	const shown = 20
	lines := strings.Split(strings.TrimSpace(output), "\n")
	lines = lines[max(0, len(lines)-shown):]
	return buildStatus{Title: title, Detail: strings.TrimSpace(prefix + reason + "\n\n" + strings.Join(lines, "\n")), Stopped: who}
}
