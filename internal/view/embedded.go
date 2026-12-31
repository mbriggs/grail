package view

import (
	"embed"
	"io/fs"
	"sync"
)

// embedded finds the views that this process already compiled from the same files. An
// embed.FS never changes, so a test that builds a site again needn't compile them again.
type embedded struct {
	files embed.FS
	dir   string
}

type compiled struct {
	from             embedded
	entry            key
	layout, revision string
}

var compiledViews sync.Map // From compiled to renderTree.

// LoadEmbedded is Load for the files in a folder of an embed.FS. Sets share what they
// compile, but not a later Reload.
func LoadEmbedded(files embed.FS, dir string, entries ...Binding) (*Set, error) {
	sub, err := fs.Sub(files, dir)
	if err != nil {
		return nil, err
	}
	return load(sub, nil, &embedded{files: files, dir: dir}, entries)
}

func (e *embedded) id(entry entryBinding, layout string) compiled {
	if e == nil {
		return compiled{}
	}
	id := compiled{from: *e, entry: entry.key(), layout: layout}
	if fragment, ok := entry.(interface{ revision() string }); ok {
		id.revision = fragment.revision()
	}
	return id
}

func (e *embedded) find(id compiled) (renderTree, bool) {
	if e == nil {
		return renderTree{}, false
	}
	tree, ok := compiledViews.Load(id)
	if !ok {
		return renderTree{}, false
	}
	return tree.(renderTree), true
}

// keep returns the first of two that were compiled at once.
func (e *embedded) keep(id compiled, tree renderTree) renderTree {
	if e == nil {
		return tree
	}
	first, _ := compiledViews.LoadOrStore(id, tree)
	return first.(renderTree)
}
