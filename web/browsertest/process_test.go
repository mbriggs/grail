package browsertest

import (
	"net"
	"os"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestAnswersIPv6(t *testing.T) {
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "[::1]:0")
	if err != nil {
		t.Skip("this machine has no IPv6", err)
	}
	address := listener.Addr().String()
	if !answersIPv6(t.Context(), address) {
		t.Error("missed the program on", address)
	}
	testcases.Close(t, listener)
	if answersIPv6(t.Context(), address) {
		t.Error("found a program that is gone")
	}
}

// Playwright's end cancels what is still starting. An interrupt must stay harmless after it,
// while the databases go.
func TestInterruptAfterStop(t *testing.T) {
	t.Setenv(launched, "1")
	suite := New(t)
	suite.stop()
	if suite.ctx.Err() == nil {
		t.Fatal("still running")
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(os.Interrupt); err != nil { // Without a handler this ends the test run.
		t.Skip("this system can't interrupt a process", err)
	}
	time.Sleep(50 * time.Millisecond)
}
