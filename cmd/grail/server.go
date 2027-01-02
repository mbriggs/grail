package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/migrate"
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
	noReload := flags.Bool("no-reload", false, "disable development reloads")
	debugErrors := flags.Bool("debug-errors", false, "log error messages and database codes during local development")
	flags.Func("worker", "local worker package, e.g. ./cmd/worker", func(value string) error {
		name, ok := strings.CutPrefix(value, "./")
		if !ok || name == "." || !fs.ValidPath(name) || strings.Contains(name, "...") {
			return errors.New("expected a local worker package such as ./cmd/worker")
		}
		worker = value
		return nil
	})
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() != 0 || port < 0 || port > 65535 {
		return errors.New("usage: grail server [-b HOST] [-p PORT] [--no-reload] [--debug-errors] [--worker ./cmd/worker]")
	}
	env, err := migrate.Environment(c.getenv("GRAIL_ENV"))
	if err != nil {
		return err
	}
	development := env == "development"
	if *debugErrors && !development {
		return errors.New("grail server --debug-errors requires development")
	}
	// Explicitly clear inherited debug output for both child processes.
	child := make(map[string]string, len(c.env)+2)
	maps.Copy(child, c.env)
	child["GRAIL_ENV"] = env // The app refuses to start without one.
	child["GRAIL_DEBUG_ERRORS"] = ""
	if *debugErrors {
		child["GRAIL_DEBUG_ERRORS"] = "1"
	}
	c.env = child
	if development {
		c.secret = c.developmentSecret()
	}
	reload := !*noReload && development
	return c.runServer(ctx, net.JoinHostPort(host, strconv.Itoa(port)), worker, reload)
}

func (c cli) runServer(ctx context.Context, addr, worker string, reload bool) (result error) {
	tmp, err := os.MkdirTemp("", "grail-server-")
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.RemoveAll(tmp); cleanupErr != nil {
			result = errors.Join(result, cleanupErr)
		}
	}()
	if reload {
		return c.watchServer(ctx, tmp, addr, worker)
	}
	build, err := c.compileServer(ctx, filepath.Join(tmp, "a"), addr, worker, false)
	if err != nil {
		return err
	}
	build.start(func() {})
	return build.wait()
}

func (c cli) compileServer(ctx context.Context, tmp, addr, worker string, reload bool) (serverBuild, error) {
	if err := os.MkdirAll(tmp, 0700); err != nil {
		return serverBuild{}, err
	}
	group, stop := context.WithCancel(ctx)
	app, err := c.buildServer(group, filepath.Join(tmp, "app"), ".")
	if err != nil {
		stop()
		return serverBuild{}, err
	}
	views := ""
	if reload {
		views = "1"
	}
	app.Env = append(app.Env, "GRAIL_ADDR="+addr, "GRAIL_RELOAD_VIEWS="+views)
	ready := ""
	if !reload {
		app.Env = append(app.Env, "GRAIL_READY_FILE=", deverror.Env+"=")
	} else {
		ready = filepath.Join(tmp, "address")
		// Each slot is reused, so drop the previous app's address.
		if err := os.Remove(ready); err != nil && !os.IsNotExist(err) {
			stop()
			return serverBuild{}, err
		}
		app.Env = append(app.Env, "GRAIL_READY_FILE="+ready, "GRAIL_TRUSTED_PROXIES="+c.trust.env, deverror.Env+"="+c.trust.token)
	}
	commands := []*exec.Cmd{app}
	if worker == "" {
		app.Stdin = os.Stdin
	} else {
		jobs, err := c.buildServer(group, filepath.Join(tmp, "worker"), worker)
		if err != nil {
			stop()
			return serverBuild{}, err
		}
		commands = append(commands, jobs)
	}
	return serverBuild{ready: ready, exited: new(atomic.Bool), reload: reload, processes: commands, stop: stop, done: make(chan childExit, len(commands))}, nil
}

func (c cli) buildServer(ctx context.Context, path, pkg string) (*exec.Cmd, error) {
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	// #nosec G204 -- Fixed go build arguments, private output path and either "." or a validated ./worker package.
	build := exec.CommandContext(ctx, "go", "build", "-o", path, pkg)
	build.Dir = c.dir
	build.Env = c.environ()
	build.Stdout, build.Stderr = os.Stderr, os.Stderr // Commands such as routes print their result to stdout.
	if c.buildLog != nil {
		build.Stderr = c.buildLog
	}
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
	if c.secret != "" {
		cmd.Env = append(cmd.Env, secretEnv+"="+c.secret)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

	cmd.WaitDelay = 15 * time.Second
	return cmd, nil
}

func serveProcess(cmd *exec.Cmd) error {
	err := runChild(cmd)
	if errors.Is(err, context.Canceled) && (cmd.ProcessState == nil || cmd.ProcessState.Success()) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}
