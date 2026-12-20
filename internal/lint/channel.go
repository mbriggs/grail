package lint

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

// An explicit Channel suffix distinguishes subscription handlers from
// factories and adapters that also return an Action Cable channel.
func (c *checker) channels(filename string) {
	filename = filepath.ToSlash(filepath.Clean(strings.ReplaceAll(filename, `\`, "/")))
	path := "/" + filename
	i := strings.LastIndex(path, "/web/")
	if i < 0 || c.info == nil {
		return
	}
	rel := path[i+len("/web/"):]
	for _, decl := range c.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasSuffix(fn.Name.Name, "Channel") || !c.returnsChannel(fn) {
			continue
		}
		want := naming.Snake(fn.Name.Name) + ".go"
		if !strings.HasPrefix(rel, "channels/") {
			want = "web/channels/" + want
		} else if filepath.Base(filename) == want {
			continue
		}
		c.report(fn.Name.Pos(), "[channel-layout] move "+fn.Name.Name+" to "+want)
	}
}

func (c *checker) returnsChannel(fn *ast.FuncDecl) bool {
	sig, ok := c.info.TypeOf(fn.Name).(*types.Signature)
	if !ok || sig.Results().Len() != 2 {
		return false
	}
	channel, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Named)
	if !ok {
		return false
	}
	obj := channel.Obj()
	return obj.Name() == "Channel" && obj.Pkg() != nil &&
		obj.Pkg().Path() == "github.com/mbriggs/grail/actioncable" &&
		types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
}
