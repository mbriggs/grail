package main

import (
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"time"
)

func bench(r runner) error {
	if err := smoke(r); err != nil {
		return err
	}
	if err := r.events([]string{"-require", prefix + "cmd/grail.TestShopEditLoop"}, "-tags=editloop", "-count=1", "-timeout=12m", "-run=^TestShopEditLoop$", "./cmd/grail"); err != nil {
		return err
	}
	if err := compile(r, 0); err != nil {
		return err
	}
	if err := compile(r, 32); err != nil {
		return err
	}
	binary := r.tmp + "/campfire"
	if err := r.run("go", "build", "-o", binary, "./examples/campfire"); err != nil {
		return err
	}
	info, err := os.Stat(binary)
	if err != nil {
		return err
	}
	if info.Size() > 120_000_000 {
		return fmt.Errorf("campfire binary %d bytes exceeds 120MB", info.Size())
	}
	return nil
}

func compile(r runner, tables int) error {
	r = r.with("GOMAXPROCS=6")
	pkg := prefix + "examples/campfire/chat"
	target := pkg
	var files []string
	if tables == 0 {
		names, err := r.command("go", "list", "-f", `{{join .GoFiles " "}}`, pkg).Output()
		if err != nil {
			return err
		}
		for _, name := range strings.Fields(string(names)) {
			files = append(files, "examples/campfire/chat/"+name)
		}
	} else {
		pkg = prefix + "recordgen/testdata/scale"
		raw, err := r.command("go", "run", "./recordgen/testdata/benchschema", fmt.Sprintf("-tables=%d", tables)).Output()
		if err != nil {
			return err
		}
		target = r.tmp + "/scale.go"
		if err := os.WriteFile(target, raw, 0600); err != nil { //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
			return err
		}
		files = []string{target}
	}
	return compileFiles(r, pkg, target, files, tables)
}

func compileFiles(r runner, pkg, target string, files []string, tables int) error {
	imports, err := r.command("go", "list", "-f", `{{join .Imports " "}}`, target).Output()
	if err != nil {
		return err
	}
	raw, err := r.command("go", append([]string{"list", "-deps", "-export", "-f", "{{if .Export}}packagefile {{.ImportPath}}={{.Export}}{{end}}"}, strings.Fields(string(imports))...)...).Output()
	if err != nil {
		return err
	}
	if err := os.WriteFile(r.tmp+"/imports", raw, 0600); err != nil { //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
		return err
	}
	// Reserve space for the compiler's non-heap mappings and other
	// allocations counted by the OS in peak RSS.
	limits := map[int][2]int64{0: {20, 2000}, 32: {45, 3500}, 100: {180, 8000}}[tables]
	r = r.with(fmt.Sprintf("GOMEMLIMIT=%d", limits[1]*750_000))
	cmd := r.command("go", append([]string{"tool", "compile", "-p", pkg, "-importcfg", r.tmp + "/imports", "-pack", "-c", "6", "-o", r.tmp + "/package.a"}, files...)...)
	cmd.Stdout = r.out
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return err
	}
	elapsed := time.Since(start)
	usage := reflect.ValueOf(cmd.ProcessState.SysUsage()).Elem().FieldByName("Maxrss")
	if !usage.IsValid() {
		return fmt.Errorf("RSS unavailable on %s", runtime.GOOS)
	}
	rss := usage.Int()
	if runtime.GOOS != "darwin" {
		rss *= 1024
	}
	_, _ = fmt.Fprintf(r.out, "%s tables=%d elapsed=%s peakRSS=%d\n", pkg, tables, elapsed, rss)
	if elapsed > time.Duration(limits[0])*time.Second || rss > limits[1]*1_000_000 {
		return fmt.Errorf("compile exceeded %ds or %dMB", limits[0], limits[1])
	}
	return nil
}
