package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// Build before starting so signals go directly to the application process.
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
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || port < 0 || port > 65535 {
		return errors.New("usage: grail server [-b HOST] [-p PORT]")
	}
	return c.runServer(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
}

func (c cli) runServer(ctx context.Context, addr string) error {
	tmp, err := os.MkdirTemp("", "grail-server-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "app")
	build := exec.CommandContext(ctx, "go", "build", "-o", path, ".")
	build.Dir = c.dir
	build.Env = c.environ()
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Dir = c.dir
	reload := ""
	if env := c.getenv("GRAIL_ENV"); env == "" || env == "development" {
		reload = "1"
	}
	cmd.Env = append(c.environ(), "GRAIL_ADDR="+addr, "GRAIL_RELOAD_VIEWS="+reload)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	if err := cmd.Run(); err != nil && !(errors.Is(err, context.Canceled) && cmd.ProcessState != nil && cmd.ProcessState.Success()) {
		return err
	}
	return nil
}
