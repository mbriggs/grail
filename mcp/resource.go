package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// About is what a kind of record is called, and what can be asked of it.
type About struct {
	Kind, Description string
	// Key says what follows the kind in a ref, as in "the order number".
	Key string
	// Shape is what a key looks like. Refs that fit are logged, so a key mustn't be a
	// personal detail, such as an email address.
	Shape *regexp.Regexp
	// Bare is what a key looks like that people write without its kind.
	Bare *regexp.Regexp
	// Until are the states that wait can wait for. It stops early at one of Failed.
	Until, Failed []string
	// Sorts are the orders of a list, and the first is the usual one.
	Sorts []string
}

// Resource is a kind of record that agents find, get and wait for, as a caller of type
// C. F holds the filters of a list. A resource without List can't be found, only got by
// its key.
//
// Every function that reads receives the caller. A scope says what kinds of records a
// caller may read, and not which ones, so Load and List must leave out the others.
type Resource[C Caller, T, F any] struct {
	About
	// Scope is what a caller needs to read these at all.
	Scope string
	// Load returns sql.ErrNoRows for a key that names nothing the caller may see.
	Load func(ctx context.Context, db record.DB, who C, key string) (T, error)
	// List returns one page and how many there are in all.
	List  func(ctx context.Context, db record.DB, who C, filter F, page Page) ([]T, int64, error)
	KeyOf func(T) string
	// State is nil for a record without one.
	State func(T) string
	// Summary is a row of a list. It writes a JSON object, as Fields does.
	Summary func(T) any
	// Fields are what a write is compared by, so leave out what changes by itself.
	Fields func(ctx context.Context, db record.DB, who C, row T) (any, error)
	// Links are the refs of related records. Those that the caller can't read are left out.
	Links func(T) map[string]string
	// Includes are details that an agent asks for by name.
	Includes []Include[C, T]
	Writes   []Action[C, T]
	// Offers are writes on no one record that fit this one.
	Offers []Offer[T]
	// LogValues logs the fields before and after each write, and not only the names of
	// those that changed. Keep personal details out of Fields then.
	LogValues bool
}

// Page is the part of a list to read.
type Page struct {
	Sort          string
	Offset, Limit int
}

// Include is a detail of a record that is too long to send unasked.
type Include[C Caller, T any] struct {
	Name  string
	Build func(ctx context.Context, db record.DB, who C, row T) (any, error)
}

const (
	usualLimit = 25
	maxLimit   = 100
	cursorLife = 24 * time.Hour
)

// resource is a Resource of any type.
type resource[C Caller] interface {
	about() About
	scope() string
	filters() *schema
	includes() []string
	find(ctx context.Context, s *Server[C], who C, q query) (any, error)
	get(ctx context.Context, s *Server[C], who C, key string, include []string) (any, error)
	// locate reads a record's state and summary.
	locate(ctx context.Context, db record.DB, who C, key string) (found, error)
}

type found struct {
	ref, state string
	facts      map[string]any
}

type query struct {
	Resource string         `json:"resource"`
	Filter   map[string]any `json:"filter"`
	Sort     string         `json:"sort"`
	Limit    int            `json:"limit"`
	Cursor   string         `json:"cursor"`
}

// cursor is where the next page starts, and in which list.
type cursor struct {
	Offset      int
	Query, Whom string
}

// bound is a Resource with the schema of its filters.
type boundResource[C Caller, T, F any] struct {
	Resource[C, T, F]
	filter *schema
	writes []offerer[C, T]
}

func (r Resource[C, T, F]) addTo(s *Server[C]) error {
	var missing []string
	for _, part := range []struct {
		name string
		has  bool
	}{
		{"Kind", r.Kind != ""}, {"Description", r.Description != ""}, {"Key", r.Key != ""}, {"Shape", r.Shape != nil}, {"Scope", r.Scope != ""},
		{"Load", r.Load != nil}, {"KeyOf", r.KeyOf != nil}, {"Summary", r.Summary != nil}, {"Fields", r.Fields != nil},
		{"List", r.List != nil || len(r.Sorts) == 0}, {"Sorts", r.List == nil || len(r.Sorts) > 0}, {"State", r.State != nil || len(r.Until) == 0},
	} {
		if !part.has {
			missing = append(missing, part.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("resource %q needs %s", r.Kind, strings.Join(missing, ", "))
	}
	if s.kinds[r.Kind] != nil {
		return fmt.Errorf("resource %q is there twice", r.Kind)
	}
	if err := r.checkIncludes(); err != nil {
		return err
	}
	filter, err := r.filterSchema()
	if err != nil {
		return err
	}
	bound := boundResource[C, T, F]{Resource: r, filter: filter}
	on := target[C, T]{r.Kind, r.Scope, r.LogValues, r.load, r.ref, func(ctx context.Context, db record.DB, who C, row T) (snapshot, error) {
		fields, err := r.Fields(ctx, db, who, row)
		return snapshot{r.state(row), fields}, err
	}}
	var problems []error
	for _, write := range r.Writes {
		offers, err := write.bind(s, on)
		if err != nil {
			problems = append(problems, fmt.Errorf("resource %q: %w", r.Kind, err))
		}
		bound.writes = append(bound.writes, offers)
	}
	for _, o := range r.Offers {
		s.offered[r.Kind] = append(s.offered[r.Kind], o.Tool)
	}
	if len(problems) > 0 {
		return errors.Join(problems...)
	}
	s.resources = append(s.resources, bound)
	s.kinds[r.Kind] = bound
	return nil
}

// filterSchema is nil for a resource without a list.
func (r Resource[C, T, F]) filterSchema() (*schema, error) {
	if r.List == nil {
		return nil, nil //nolint:nilnil // There is nothing to filter.
	}
	filter, err := schemaFor[F]()
	if err != nil {
		return nil, fmt.Errorf("resource %q: %w", r.Kind, err)
	}
	if filter.Type != "object" {
		return nil, fmt.Errorf("resource %q: its filters must be a struct", r.Kind)
	}
	return filter, nil
}

// checkIncludes refuses names that get already uses in its answer.
func (r Resource[C, T, F]) checkIncludes() error {
	taken := []string{"ref", "state", "fields", "refs", "actions"}
	for _, include := range r.Includes {
		if include.Name == "" || include.Build == nil {
			return fmt.Errorf("resource %q: include %q needs a Name and Build", r.Kind, include.Name)
		}
		if slices.Contains(taken, include.Name) {
			return fmt.Errorf("resource %q: the include name %q is taken", r.Kind, include.Name)
		}
		taken = append(taken, include.Name)
	}
	return nil
}

func (r boundResource[C, T, F]) about() About     { return r.About }
func (r boundResource[C, T, F]) scope() string    { return r.Scope }
func (r boundResource[C, T, F]) filters() *schema { return r.filter }

func (r boundResource[C, T, F]) includes() []string {
	names := make([]string, len(r.Includes))
	for i, include := range r.Includes {
		names[i] = include.Name
	}
	return names
}

func (r Resource[C, T, F]) load(ctx context.Context, db record.DB, who C, key string) (T, error) {
	var none T
	if !r.Shape.MatchString(key) {
		return none, &Error{Code: InvalidParams, Message: "write " + r.Kind + ":key, where key is " + r.Key, Pointer: "/ref"}
	}
	row, err := r.Load(ctx, db, who, key)
	if report.IsOnly(err, sql.ErrNoRows) {
		missing := &Error{Code: NotFound, Message: "there is no " + r.Kind + " " + key}
		if r.List != nil {
			missing.Fix = []Call{{"find", map[string]any{"resource": r.Kind}}}
		}
		return none, missing
	}
	return row, err
}

func (r Resource[C, T, F]) ref(row T) string { return Ref(r.Kind, r.KeyOf(row)) }

func (r Resource[C, T, F]) state(row T) string {
	if r.State == nil {
		return ""
	}
	return r.State(row)
}

func (r boundResource[C, T, F]) locate(ctx context.Context, db record.DB, who C, key string) (found, error) {
	row, err := r.load(ctx, db, who, key)
	if err != nil {
		return found{}, err
	}
	facts, err := object(r.Summary(row))
	return found{r.ref(row), r.state(row), facts}, err
}

// page turns a query into the filters and the part of the list that it asks for.
func (r boundResource[C, T, F]) page(s *Server[C], who C, q query) (filter F, page Page, of string, err error) {
	if q.Filter == nil {
		q.Filter = map[string]any{}
	}
	if err = r.filter.check(q.Filter, "/filter"); err != nil {
		return filter, page, "", err
	}
	if filter, err = into[F](q.Filter); err != nil {
		return filter, page, "", err
	}
	if q.Sort == "" {
		q.Sort = r.Sorts[0]
	}
	if !slices.Contains(r.Sorts, q.Sort) {
		return filter, page, "", &Error{Code: InvalidParams, Message: r.Kind + " sorts by " + strings.Join(r.Sorts, ", "), Pointer: "/sort"}
	}
	if q.Limit == 0 {
		q.Limit = usualLimit
	}
	page = Page{Sort: q.Sort, Limit: q.Limit}
	if of, err = s.digest([]any{r.Kind, q.Filter, q.Sort}); err != nil || q.Cursor == "" {
		return filter, page, of, err
	}
	at, err := s.cursors.VerifyAt(q.Cursor, s.settings.Now())
	if err != nil || at.Whom != who.Actor() {
		return filter, page, "", &Error{Code: InvalidParams, Message: "cursor isn't one that find returned, or it has expired", Pointer: "/cursor"} //nolint:nilerr // Why doesn't matter.
	}
	if at.Query != of {
		return filter, page, "", &Error{Code: InvalidParams, Message: "this cursor belongs to another query; leave it out to start again", Pointer: "/cursor"}
	}
	page.Offset = at.Offset
	return filter, page, of, nil
}

func (r boundResource[C, T, F]) find(ctx context.Context, s *Server[C], who C, q query) (any, error) {
	filter, page, of, err := r.page(s, who, q)
	if err != nil {
		return nil, err
	}
	rows, total, err := r.List(ctx, s.settings.DB, who, filter, page)
	if err != nil {
		return nil, err
	}
	list := make([]map[string]any, len(rows))
	for i, row := range rows {
		if list[i], err = object(r.Summary(row)); err != nil {
			return nil, err
		}
		list[i]["ref"] = r.ref(row)
		if state := r.state(row); state != "" {
			list[i]["state"] = state
		}
		list[i] = fit(list[i])
	}
	answer := map[string]any{"rows": list, "total": total}
	if next := page.Offset + len(rows); len(rows) > 0 && int64(next) < total {
		if answer["next_cursor"], err = s.cursors.Sign(cursor{next, of, who.Actor()}, s.settings.Now().Add(cursorLife)); err != nil {
			return nil, err
		}
	}
	return answer, nil
}

func (r boundResource[C, T, F]) get(ctx context.Context, s *Server[C], who C, key string, include []string) (any, error) {
	db := s.settings.DB
	row, err := r.load(ctx, db, who, key)
	if err != nil {
		return nil, err
	}
	fields, err := r.Fields(ctx, db, who, row)
	if err != nil {
		return nil, err
	}
	actions := []offer{}
	for _, write := range r.writes {
		var made offer
		if made, err = write(ctx, db, who, row); err != nil {
			return nil, err
		}
		actions = append(actions, made)
	}
	for _, more := range r.Offers {
		c := s.declared[more.Tool]
		actions = append(actions, more.on(c.refusal(who), c.Input, row))
	}
	answer := map[string]any{"ref": r.ref(row), "fields": fields, "actions": actions}
	if state := r.state(row); state != "" {
		answer["state"] = state
	}
	if r.Links != nil {
		answer["refs"] = s.readable(who, r.Links(row))
	}
	for _, name := range include {
		i := slices.IndexFunc(r.Includes, func(i Include[C, T]) bool { return i.Name == name })
		if i < 0 {
			offers := "none"
			if len(r.Includes) > 0 {
				offers = strings.Join(r.includes(), ", ")
			}
			return nil, &Error{Code: InvalidParams, Message: r.Kind + " has no include " + name + "; it offers " + offers, Pointer: "/include"}
		}
		if _, built := answer[name]; built {
			continue // It was named twice.
		}
		if answer[name], err = r.Includes[i].Build(ctx, db, who, row); err != nil {
			return nil, err
		}
	}
	return answer, nil
}

// object is a value as the JSON object it writes.
func object(value any) (map[string]any, error) {
	data, err := encode(value)
	if err != nil {
		return nil, err
	}
	read, err := parse(data)
	if err != nil {
		return nil, err
	}
	fields, ok := read.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("mcp: %T doesn't write a JSON object", value)
	}
	return fields, nil
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
