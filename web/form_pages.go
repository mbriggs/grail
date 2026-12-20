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
func FormPages[C, T, I any, P formController[C]](dir string, find func(P, context.Context, int64) (T, error), form func(FormTarget, T, *http.Request) (Form[T], I)) ResourceForms[P, T] {
	newPage := Page(dir+"/new", func(c P, _ context.Context) (Form[T], error) {
		var zero T
		f, _ := form(c.Form(0), zero, nil)
		return f, nil
	})
	edit := Page(dir+"/edit", WithID(func(c P, ctx context.Context, id int64) (Form[T], error) {
		row, err := find(c, ctx, id)
		if err != nil {
			return Form[T]{}, err
		}
		f, _ := form(c.Form(id), row, nil)
		return f, nil
	}))
	return ResourceForms[P, T]{New: newPage, Edit: edit, find: find}
}

// ResourceForms shares typed pages between initial display and rejected writes.
type ResourceForms[P controller, T any] struct {
	find      func(P, context.Context, int64) (T, error)
	conflict  error
	New, Edit PageAction[P, Form[T]]
}

type pageController[C any] interface {
	controllerPointer[C]
	LoadViews(...ViewBinding)
}

// BindPages loads the four read pages of an HTML resource and binds their
// actions. Supply Create, Update, Destroy and any Custom actions in methods.
// As with BindActions, wrappers run before the controller's filters.
func BindPages[C, I, S, T any, P pageController[C]](base C, index PageAction[P, I], show PageAction[P, S], forms ResourceForms[P, T], methods Methods[P], wrap ...func(http.HandlerFunc) http.HandlerFunc) Actions {
	if methods.Index != nil || methods.Show != nil || methods.New != nil || methods.Edit != nil {
		panic("web: BindPages already binds Index, Show, New and Edit")
	}
	P(&base).LoadViews(index, show, forms.New, forms.Edit)
	methods.Index, methods.Show = index.Run, show.Run
	methods.New, methods.Edit = forms.New.Run, forms.Edit.Run
	return BindActions(base, methods, wrap...)
}

// Invalid redisplays submitted values. Recheck access to an existing record
// before redisplaying its edit form, even when input conversion failed.
func (pages ResourceForms[P, T]) Invalid(c P, ctx context.Context, f Form[T]) (Response, error) {
	if f.ID == 0 {
		return pages.New.Render(c, f, http.StatusUnprocessableEntity), nil
	}
	return pages.redisplayEdit(c, ctx, f, http.StatusUnprocessableEntity)
}

func (pages ResourceForms[P, T]) redisplayEdit(c P, ctx context.Context, f Form[T], status int) (Response, error) {
	if _, err := pages.find(c, ctx, f.ID); err != nil {
		return nil, err
	}
	return pages.Edit.Render(c, f, status), nil
}

// AfterSave redisplays validation errors. If WithConflict is configured,
// a stale edit keeps the submitted fields and version. When Form.Stale is
// true, link to EditorPath so the reader can review the latest version.
// Database and cleanup failures still reach the application's error handler.
func (pages ResourceForms[P, T]) AfterSave(c P, ctx context.Context, f Form[T], success Response, err error) (Response, error) {
	if err != nil && errtree.Single(err, nil) {
		if issues, ok := errors.AsType[model.Errors[T]](err); ok && issues.Len() > 0 {
			f.AddErrors(issues)
			return pages.Invalid(c, ctx, f)
		}
		if f.ID != 0 && f.submitted != nil && errors.Is(err, pages.conflict) {
			f.Stale = true
			return pages.redisplayEdit(c, ctx, f, http.StatusConflict)
		}
	}
	return pages.AfterWrite(success, err)
}

// WithConflict maps a stale write to 409 for this resource.
func (pages ResourceForms[P, T]) WithConflict(stale error) ResourceForms[P, T] {
	pages.conflict = stale
	return pages
}

// AfterWrite returns the success response only when the write succeeded.
func (pages ResourceForms[P, T]) AfterWrite(success Response, err error) (Response, error) {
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
func WithVersion[P controller, V int32 | int64](action func(P, context.Context, int64, V) (Response, error)) func(P, context.Context) (Response, error) {
	if action == nil {
		panic("web: nil versioned action")
	}
	return WithID(func(c P, ctx context.Context, id int64) (Response, error) {
		r := c.currentRequest()
		v, err := params.Scalar[V](r.PostForm["version"])
		if err != nil || v < 0 || r.MultipartForm != nil && len(r.MultipartForm.File["version"]) > 0 {
			//nolint:nilerr // Invalid versions are handled client errors with a complete HTTP response.
			return Head(http.StatusBadRequest), nil
		}
		return action(c, ctx, id, v)
	})
}
