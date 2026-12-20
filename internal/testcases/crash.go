package testcases

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"time"
)

const checkpoint = "grail: waiting for parent to kill child"

// AwaitKill marks a precise point inside a child operation. The parent
// never treats process startup or an unrelated crash as reaching the point.
func AwaitKill(ctx context.Context) error {
	if _, err := fmt.Fprintln(os.Stdout, checkpoint); err != nil {
		return err
	}
	// A re-executed test has no test timeout. Keep a timer live so Go
	// cannot declare deadlock while the parent schedules the kill.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	<-ctx.Done()
	return ctx.Err()
}

// KillChild relaunches a single test in this binary. Its child branch must
// call AwaitKill when it reaches the desired state.
func KillChild(ctx context.Context, test string, env ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := Reexec(ctx, "-test.run=^"+regexp.QuoteMeta(test)+"$")
	cmd.Env = append(os.Environ(), env...)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	var reached bool
	var output bytes.Buffer
	for scanner.Scan() {
		if scanner.Text() == checkpoint {
			reached = true
			break
		}
		output.WriteString(scanner.Text())
		output.WriteByte('\n')
	}
	stopErr := KillAndWait(cmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !reached {
		detail := fmt.Errorf("%s exited before checkpoint\n%s%s", test, output.String(), diagnostics.String())
		return errors.Join(detail, scanner.Err(), stopErr)
	}
	if stopErr != nil && diagnostics.Len() > 0 {
		return fmt.Errorf("%w: %s", stopErr, diagnostics.String())
	}
	return stopErr
}

// KillAndWait reaps a started process and requires abnormal termination.
func KillAndWait(cmd *exec.Cmd) error {
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	if killErr != nil {
		return errors.Join(killErr, waitErr)
	}
	var exit *exec.ExitError
	if !errors.As(waitErr, &exit) || runtime.GOOS != "windows" && exit.Exited() {
		return errors.Join(errors.New("child was not killed"), waitErr)
	}
	return nil
}
