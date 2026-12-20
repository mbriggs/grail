package main

import (
	"os"

	"github.com/mbriggs/grail/internal/sourcefile"
)

// Keep source reads and replacements relative to the directory that was opened.
// A directory change during formatting must not redirect writes outside the tree.
func readSource(dir, name string) (data []byte, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer closeResource(root, &err)
	return root.ReadFile(name)
}

func replaceFile(root *os.Root, name string, data []byte, mode os.FileMode) error {
	return sourcefile.Publish(root, name, mode, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	}, nil)
}
