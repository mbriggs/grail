package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/view"
)

func (c cli) format(args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("grail fmt", flag.ContinueOnError)
	filename := flags.String("stdin-filename", "<stdin>", "use this filename for diagnostics and template type when reading stdin")
	write := flags.Bool("w", false, "write formatted templates in place")
	check := flags.Bool("check", false, "report templates that need formatting and exit unsuccessfully")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *write && *check {
		return errors.New("grail fmt: choose either -w or --check")
	}
	process := func(name string, data []byte, mode os.FileMode) error {
		src := string(data)
		result, err := view.Format(name, src)
		if err != nil {
			return err
		}
		switch {
		case !*check && !*write:
			_, err = io.WriteString(out, result)
			return err
		case src == result:
			return nil
		case *check:
			return fmt.Errorf("%s: needs formatting", name)
		default:
			return replaceFile(name, []byte(result), mode.Perm())
		}
	}
	if flags.NArg() == 0 {
		if *write {
			return errors.New("grail fmt -w requires a file or directory")
		}
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		return process(*filename, data, 0)
	}
	if *filename != "<stdin>" {
		return errors.New("grail fmt: --stdin-filename cannot be combined with paths")
	}
	return c.walkFiles(flags.Args(), process, ".grail")
}

func (c cli) walkFiles(paths []string, process func(string, []byte, os.FileMode) error, extensions ...string) error {
	var problems []error
	for _, arg := range paths {
		root := c.path(arg)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !slices.Contains(extensions, filepath.Ext(path)) {
				if path == root {
					return fmt.Errorf("%s: expected a regular %s file or directory", path, strings.Join(extensions, " or "))
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := process(path, data, info.Mode()); err != nil {
				problems = append(problems, err)
			}
			return nil
		})
		if err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
