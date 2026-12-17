package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (c cli) server(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("server", flag.ContinueOnError)
	host, port := "127.0.0.1", 3000
	if addr := c.getenv("GRAIL_ADDR"); addr != "" {
		h, p, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		port, err = strconv.Atoi(p)
		if err != nil {
			return err
		}
		host = h
	}
	bind := func(value string) error {
		if value == "" {
			return errors.New("empty binding")
		}
		host = value
		return nil
	}
	flags.Func("binding", "listen address", bind)
	flags.Func("b", "listen address", bind)
	flags.IntVar(&port, "port", port, "listen port")
	flags.IntVar(&port, "p", port, "listen port")
	var worker string
	flags.Func("worker", "local worker package, e.g. ./cmd/worker", func(value string) error {
		name, ok := strings.CutPrefix(value, "./")
		if !ok || name == "." || !fs.ValidPath(name) || strings.Contains(name, "...") {
			return errors.New("expected a local worker package such as ./cmd/worker")
		}
		worker = value
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || port < 0 || port > 65535 {
		return errors.New("usage: grail server [-b HOST] [-p PORT] [--worker ./cmd/worker]")
	}
	return c.runServer(ctx, net.JoinHostPort(host, strconv.Itoa(port)), worker)
}

func (c cli) runServer(ctx context.Context, addr, worker string) error {
	tmp, err := os.MkdirTemp("", "grail-server-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	group, stop := context.WithCancel(ctx)
	defer stop()
	app, err := c.buildServer(group, filepath.Join(tmp, "app"), ".")
	if err != nil {
		return err
	}
	reload := ""
	if env := c.getenv("GRAIL_ENV"); env == "" || env == "development" {
		reload = "1"
	}
	app.Env = append(app.Env, "GRAIL_ADDR="+addr, "GRAIL_RELOAD_VIEWS="+reload)
	if worker == "" {
		app.Stdin = os.Stdin
		return serveProcess(app)
	}
	jobs, err := c.buildServer(group, filepath.Join(tmp, "worker"), worker)
	if err != nil {
		return err
	}
	// Both builds must succeed before either process can accept work.
	done := make(chan error, 2)
	for _, cmd := range []*exec.Cmd{app, jobs} {
		// Only the CLI receives terminal interrupts. CommandContext
		// forwards one interrupt to each running child.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		go func() {
			err := serveProcess(cmd)
			stop()
			done <- err
		}()
	}
	return errors.Join(<-done, <-done)
}

func (c cli) buildServer(ctx context.Context, path, pkg string) (*exec.Cmd, error) {
	build := exec.CommandContext(ctx, "go", "build", "-o", path, pkg)
	build.Dir = c.dir
	build.Env = c.environ()
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return nil, err
	}
	// go build also succeeds for libraries, writing an archive.
	if _, err := exec.LookPath(path); err != nil {
		return nil, fmt.Errorf("%s: expected an executable package: %w", pkg, err)
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Dir = c.dir
	cmd.Env = c.environ()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	return cmd, nil
}

func serveProcess(cmd *exec.Cmd) error {
	err := cmd.Run()
	if errors.Is(err, context.Canceled) && (cmd.ProcessState == nil || cmd.ProcessState.Success()) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}
