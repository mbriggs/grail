// Added by the shop owner. Only typed text is eligible for redisplay.
package web

import (
	"crypto/subtle"
	"io"
	"net/http"
	"os"

	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

func importDraft(r *http.Request, body *string) (bool, error) {
	header, ok := web.SingleFile(r, "draft", 4096)
	if !ok || r.MultipartForm != nil && len(r.MultipartForm.File["import_key"]) != 0 {
		return false, nil
	}
	keys := r.PostForm["import_key"]
	if header == nil {
		return len(keys) == 0 || len(keys) == 1 && keys[0] == "", nil
	}
	key, err := params.Scalar[string](keys)
	if err != nil || key == "" || subtle.ConstantTimeCompare([]byte(key), []byte(os.Getenv("SHOP_IMPORT_KEY"))) != 1 || *body != "" {
		return false, nil
	}
	file, err := header.Open()
	if err != nil {
		return false, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return false, err
	}
	text, err := params.Scalar[string]([]string{string(data)})
	if err != nil {
		return false, nil
	}
	*body = text
	return true, nil
}
