package web

import (
	"mime/multipart"
	"net/http"
)

// CheckMultipart rejects files submitted under bound scalar names, including
// when a text part with the same name is also present. Call after binding
// controls and before Valid. Files under other names remain available.
func (f *Form[T]) CheckMultipart(form *multipart.Form) {
	if form == nil || len(form.File) == 0 {
		return
	}
	for i := range f.Fields {
		field := &f.Fields[i]
		if len(form.File[field.Name]) != 0 {
			field.parseError = "Expected a text value."
			field.Error = field.parseError
		}
	}
}

// SingleFile reads one optional file field after Forms has parsed the request.
// An omitted or unselected control returns (nil, true). Mixed, repeated,
// nonempty text or oversized parts return (nil, false). Open and close the
// file within the request. The filename and content type come from the client.
func SingleFile(r *http.Request, name string, maxBytes int64) (*multipart.FileHeader, bool) {
	values := r.PostForm[name]
	if len(values) > 1 || len(values) == 1 && values[0] != "" {
		return nil, false
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File[name]) == 0 {
		return nil, true
	}
	files := r.MultipartForm.File[name]
	if len(values) != 0 || len(files) != 1 || files[0].Size > maxBytes {
		return nil, false
	}
	return files[0], true
}
