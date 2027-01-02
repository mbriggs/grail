package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
)

// The files of the lexxy 1.0.4 gem, unchanged. The license file also covers the
// libraries inside the script. The controller is ours.
//
//go:embed lexxy
var lexxyFiles embed.FS

// The script is large and most pages have no editor, so nothing loads it yet.
const lexxyNotes = `Lexxy is in web/assets. To edit a text field with it, write
  {{ f.Row("body", data: {controller: "rich-text"}) }}
and add its styles to that page:
  {{ StylesheetLinkTag("lexxy-editor.css") }}
  {{ StylesheetLinkTag("lexxy-content.css") }}
Say what may be saved with a richtext.Policy.
A page that only shows the text needs lexxy-content.css and class="lexxy-content".`

// An application with its own import map loads its controllers in its own way.
const lexxyFilesNotes = `Lexxy is in web/assets. There's no web/importmap.go, so the controller for forms is left out.
Run grail generate javascript and this command again to get it, or load the editor yourself:
  await import("/assets/lexxy.min.js")`

const richTextController = "web/assets/controllers/rich_text_controller.js"

// lexxy installs the rich text editor as application files.
func (c cli) lexxy(args []string) (result error) {
	if len(args) != 0 {
		return errors.New("usage: grail generate lexxy")
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	_, err = root.Stat(importmapSource)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	controlled := err == nil
	files, err := lexxyPlan(root, controlled)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Println("Lexxy is already installed.")
		return nil
	}
	if err := writeScaffold(root, "", files, scaffoldUpdate{}); err != nil {
		return err
	}
	if controlled {
		fmt.Println(lexxyNotes)
	} else {
		fmt.Println(lexxyFilesNotes)
	}
	return nil
}

// An installed editor belongs to the application, as the Turbo bundle does.
func lexxyPlan(root *os.Root, controlled bool) (map[string][]byte, error) {
	sources, err := fs.Glob(lexxyFiles, "lexxy/*.*")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	// The application changes its controller, so a different one is no conflict.
	if _, err := root.Stat(richTextController); controlled && os.IsNotExist(err) {
		if files[richTextController], err = lexxyFiles.ReadFile("lexxy/controllers/rich_text_controller.js"); err != nil {
			return nil, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, source := range sources {
		want, err := lexxyFiles.ReadFile(source)
		if err != nil {
			return nil, err
		}
		target := path.Join("web/assets", path.Base(source))
		got, err := root.ReadFile(target)
		switch {
		case os.IsNotExist(err):
			files[target] = want
		case err != nil:
			return nil, err
		case !bytes.Equal(got, want):
			return nil, fmt.Errorf("%s differs from this version of Grail. To replace Lexxy, delete its files from web/assets and run this command again", target)
		}
	}
	return files, nil
}
