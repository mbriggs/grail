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
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *write && *check {
		return errors.New("grail fmt: choose either -w or --check")
	}
	process := func(root *os.Root, path string, data []byte, mode os.FileMode) error {
		name := path
		if root != nil {
			name = filepath.Join(root.Name(), path)
		}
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
			return replaceFile(root, path, []byte(result), mode.Perm())
		}
	}
	paths := flags.Args()
	if *check && len(paths) == 0 && *filename == "<stdin>" {
		paths = []string{"."}
	}
	if len(paths) == 0 || len(paths) == 1 && paths[0] == "-" {
		if *write {
			return errors.New("grail fmt -w requires a file or directory")
		}
		data, err := readTemplate(in, len(paths) == 0 && *filename == "<stdin>")
		if err != nil {
			return err
		}
		return process(nil, *filename, data, 0)
	}
	if *filename != "<stdin>" {
		return errors.New("grail fmt: --stdin-filename cannot be combined with paths")
	}
	return c.walkFiles(paths, process, ".grail")
}

// readTemplate reads standard input. Someone who gave no path at a terminal needs
// the usage, not a command that waits for them to type.
func readTemplate(in io.Reader, implied bool) ([]byte, error) {
	if implied && nothingPiped(in) {
		return nil, errors.New("usage: grail fmt [-w | --check] [FILE|DIRECTORY ... | -], or pipe a template in")
	}
	return io.ReadAll(in)
}

// nothingPiped reports a terminal. It is also true for /dev/null.
func nothingPiped(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

type processFile func(*os.Root, string, []byte, os.FileMode) error

func (c cli) walkFiles(paths []string, process processFile, extensions ...string) error {
	var problems []error
	for _, arg := range paths {
		if err := walkSources(c.path(arg), process, extensions); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func walkSources(path string, process processFile, extensions []string) (result error) {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	dir, start := path, "."
	if !info.IsDir() {
		dir, start = filepath.Dir(path), filepath.Base(path)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	var problems []error
	walkErr := fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if name != start && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "vendor" || entry.Name() == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !slices.Contains(extensions, filepath.Ext(name)) {
			if name == start {
				return fmt.Errorf("%s: expected a regular %s file or directory", path, strings.Join(extensions, " or "))
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		local := filepath.FromSlash(name)
		data, err := root.ReadFile(local)
		if err != nil {
			return err
		}
		if err := process(root, local, data, info.Mode()); err != nil {
			problems = append(problems, err)
		}
		return nil
	})
	return errors.Join(append(problems, walkErr)...)
}
