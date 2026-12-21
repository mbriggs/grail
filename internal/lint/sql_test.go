package lint

import (
	"strings"
	"testing"
)

func TestControllerSQL(t *testing.T) {
	for _, path := range []string{"web/controllers/users.go", `web\controllers\users.go`} {
		src := Source{Path: path, Filename: path, Data: []byte(`package users
import (
 r "github.com/mbriggs/grail/record"
)
func action(){r.Exec(ctx,stmt); db.Query[A,B](ctx,q)}`)}
		err := src.Check(false)
		if err == nil || !strings.Contains(err.Error(), "SQL call Query") || strings.Contains(err.Error(), "SQL call Exec") {
			t.Errorf("%s: %v", path, err)
		}
	}
}
