package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

type formController[C any] interface {
	controllerPointer[C]
	Form(int64) FormTarget
}

// FormPages binds the new and edit views to one form builder. The builder
// receives a zero row on New and a loaded row on Edit. Pass nil as the
// request when displaying initial values.
func FormPages[C, T, I any, P formController[C], K recordID](dir string, find func(P, context.Context, K) (T, error), form func(FormTarget, T, *http.Request) (Form[T], I)) ResourceForms[P, T, Form[T]] {
	return FormPagesWith(dir, find, form, func(_ P, _ context.Context, _ T, f Form[T]) (Form[T], error) { return f, nil })
}

// FormPagesWith builds extra page data for New, Edit and rejected writes.
// Build receives the current row for edits and the zero value for new records.
// Redisplay reloads the row to check access and keeps the submitted form intact.
// Build also runs on GET, before anything has been submitted.
// Return an error to abort rendering, for example if loading choices fails.
func FormPagesWith[C, T, I, D any, P formController[C], K recordID](dir string, find func(P, context.Context, K) (T, error), form func(FormTarget, T, *http.Request) (Form[T], I), build func(P, context.Context, T, Form[T]) (D, error)) ResourceForms[P, T, D] {
	newPage := Page(dir+"/new", func(c P, ctx context.Context) (D, error) {
		var zero T
		f, _ := form(c.Form(0), zero, nil)
		return build(c, ctx, zero, f)
	})
	edit := Page(dir+"/edit", WithID(func(c P, ctx context.Context, id K) (D, error) {
		row, err := find(c, ctx, id)
		if err != nil {
			var zero D
			return zero, err
		}
		f, _ := form(c.Form(int64(id)), row, nil)
		return build(c, ctx, row, f)
	}))
	reload := func(c P, ctx context.Context, id int64) (T, error) { return find(c, ctx, K(id)) }
	return ResourceForms[P, T, D]{New: newPage, Edit: edit, find: reload, build: build}
}

// ResourceForms shares typed pages between initial display and rejected writes.
type ResourceForms[P controller, T, D any] struct {
	build     func(P, context.Context, T, Form[T]) (D, error)
	find      func(P, context.Context, int64) (T, error)
	conflict  error
	New, Edit PageAction[P, D]
}

// Invalid redisplays submitted values. Recheck access to an existing record
// before redisplaying its edit form, even when input conversion failed.
func (pages ResourceForms[P, T, D]) Invalid(c P, ctx context.Context, f Form[T]) (Response, error) {
	return pages.redisplay(c, ctx, f, http.StatusUnprocessableEntity)
}

func (pages ResourceForms[P, T, D]) redisplay(c P, ctx context.Context, f Form[T], status int) (Response, error) {
	page := pages.New
	var row T
	if f.ID != 0 {
		var err error
		row, err = pages.find(c, ctx, f.ID)
		if err != nil {
			return nil, err
		}
		page = pages.Edit
	}
	data, err := pages.build(c, ctx, row, f)
	if err != nil {
		return nil, err
	}
	return page.Render(c, data, status), nil
}

// rejected moves validation errors from a write onto the form. Anything joined
// to them, such as a failed rollback, stays an error.
func (f *Form[T]) rejected(err error) bool {
	issues, ok := errors.AsType[model.Errors[T]](err)
	if !ok || issues.Len() == 0 || !errtree.Single(err, nil) {
		return false
	}
	f.AddErrors(issues)
	return true
}

// Save runs write if the form and errs hold no mistakes. A validation error
// from write, such as a taken name, goes on the form too. When it reports false
// without an error, show the form again with status 422. Use it for a form
// inside another page. ResourceForms covers New and Edit pages.
func (f *Form[T]) Save(errs model.Errors[T], write func() error) (saved bool, err error) {
	f.AddErrors(errs)
	if !f.OK() {
		return false, nil
	}
	if err = write(); f.rejected(err) {
		return false, nil
	}
	return err == nil, err
}

// AfterSave redisplays validation errors. If WithConflict is configured,
// a stale edit keeps the submitted fields and version. When Form.Stale is
// true, link to EditorPath so the reader can review the latest version.
// Database and cleanup failures still reach the application's error handler.
func (pages ResourceForms[P, T, D]) AfterSave(c P, ctx context.Context, f Form[T], success Response, err error) (Response, error) {
	if err != nil && errtree.Single(err, nil) {
		if f.rejected(err) {
			return pages.Invalid(c, ctx, f)
		}
		if f.ID != 0 && f.submitted != nil && errors.Is(err, pages.conflict) {
			f.Stale = true
			return pages.redisplay(c, ctx, f, http.StatusConflict)
		}
	}
	return pages.AfterWrite(success, err)
}

// WithConflict maps a stale write to 409 for this resource.
func (pages ResourceForms[P, T, D]) WithConflict(stale error) ResourceForms[P, T, D] {
	pages.conflict = stale
	return pages
}

// AfterWrite returns the success response only when the write succeeded.
func (pages ResourceForms[P, T, D]) AfterWrite(success Response, err error) (Response, error) {
	if err == nil {
		return success, nil
	}
	if pages.conflict != nil && errtree.Single(err, nil) && errors.Is(err, pages.conflict) {
		return RenderText("This record changed or was deleted. Check the latest version before trying again.\n", http.StatusConflict), nil
	}
	return nil, err
}

// WithVersion binds an ID and one nonnegative version from the submitted
// body. A missing, duplicate, out-of-range or file value rejects the write.
func WithVersion[P controller, K, V recordID](action func(P, context.Context, K, V) (Response, error)) func(P, context.Context) (Response, error) {
	if action == nil {
		panic("web: nil versioned action")
	}
	return WithID(nameMethod(func(c P, ctx context.Context, id K) (Response, error) {
		r := c.currentRequest()
		v, err := params.Scalar[V](r.PostForm["version"])
		if err != nil || v < 0 || r.MultipartForm != nil && len(r.MultipartForm.File["version"]) > 0 {
			//nolint:nilerr // Invalid versions are handled client errors with a complete HTTP response.
			return Head(http.StatusBadRequest), nil
		}
		forgetReturn(c.currentRequest())
		response, err := action(c, ctx, id, v)
		noteReturn(c.currentRequest(), err, action)
		return response, err
	}, action))
}
