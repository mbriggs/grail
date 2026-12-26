package web

import (
	"net/http"
	"net/url"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"
	"weak"

	"github.com/mbriggs/grail/internal/deverror"
)

// actionNames maps a handler from BindActions to its controller method. Go
// can name only the outermost wrapper, which every action shares. It stays
// empty unless the development server started the app. That server runs a new
// process for each build, so nothing needs to remove an entry.
var actionNames sync.Map

// routeSites maps a pattern to the app's own call. Go records the call to
// ServeMux, which for Routes is in this package. It fills like actionNames.
var routeSites sync.Map

type routeKey struct {
	mux     weak.Pointer[http.ServeMux] // Doesn't keep a discarded mux.
	pattern string
}

func recordSite(mux *http.ServeMux, pattern string) {
	if os.Getenv(deverror.Env) == "" {
		return
	}
	pcs := make([]uintptr, 16)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for more := true; more; {
		var f runtime.Frame
		f, more = frames.Next()
		if !strings.HasPrefix(f.Function, packageName+".") || strings.HasSuffix(f.File, "_test.go") {
			routeSites.Store(routeKey{weak.Make(mux), pattern}, f.File+":"+strconv.Itoa(f.Line))
			return
		}
	}
}

var packageName = reflect.TypeFor[App]().PkgPath()

// handlerKey tells two closures from the same function apart. Their code
// pointers are equal. The map keeps the closure, so its address stays unique.
func handlerKey[F any](h F) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&h)) // #nosec G103 -- Reads the address and never follows it.
}

func nameAction[C any, P controllerPointer[C]](h http.HandlerFunc, action string, fn controllerAction[P]) {
	if os.Getenv(deverror.Env) == "" {
		return
	}
	t := reflect.TypeFor[C]()
	receiver := t.PkgPath() + ".(*" + t.Name() + ")"
	// A page or an app's own helper hides the method, so # marks a name that
	// only says which action this is. A route such as "POST archive" says nothing new.
	name := receiver + "#" + action
	if strings.Contains(action, " ") {
		name = receiver
	}
	if method := methodUnder(fn); strings.HasPrefix(method, receiver+".") || strings.HasPrefix(method, t.PkgPath()+"."+t.Name()+".") {
		name = method
	}
	setActionName(h, name)
}

// methodNames maps what WithID and its kin return to the method inside. It fills like
// actionNames.
var methodNames sync.Map

func nameMethod[F, M any](wrapper F, method M) F {
	if os.Getenv(deverror.Env) != "" {
		methodNames.Store(handlerKey(wrapper), methodUnder(method))
	}
	return wrapper
}

func methodUnder[F any](fn F) string {
	if name, ok := methodNames.Load(handlerKey(fn)); ok {
		return name.(string)
	}
	return funcName(fn)
}

func setActionName(h http.HandlerFunc, name string) {
	// Middleware that ignores its argument returns one handler for all.
	if old, loaded := actionNames.LoadOrStore(handlerKey(h), name); loaded && old != name {
		actionNames.Store(handlerKey(h), "")
	}
}

func copyActionName(to, from http.HandlerFunc) {
	if os.Getenv(deverror.Env) == "" {
		return
	}
	if name, ok := actionNames.Load(handlerKey(from)); ok {
		setActionName(to, name.(string))
	}
}

func funcName(fn any) string {
	if f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()); f != nil {
		return f.Name()
	}
	return ""
}

// handlerName finds what answers a pattern. It returns nothing if it knows
// only a wrapper in this package.
func handlerName(mux *http.ServeMux, pattern string) string {
	h := registeredHandler(mux, pattern)
	if h == nil {
		return ""
	}
	name := ""
	if fn, ok := h.(http.HandlerFunc); ok {
		if action, _ := actionNames.Load(handlerKey(fn)); action != nil && action != "" {
			return action.(string)
		}
		name = funcName(fn)
	} else {
		t := reflect.TypeOf(h)
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() == "" {
			return ""
		}
		name = t.PkgPath() + ".(*" + t.Name() + ")"
	}
	if strings.HasPrefix(name, packageName+".") && !strings.HasSuffix(name, ")") {
		return ""
	}
	return name
}

// registeredHandler asks the mux about an address that only this pattern
// should take. It never calls the handler.
func registeredHandler(mux *http.ServeMux, pattern string) http.Handler {
	// A pattern without a method can share its path with one for GET.
	method, rest := "GRAIL", pattern
	if f := strings.Fields(pattern); len(f) == 2 {
		method, rest = f[0], f[1]
	}
	host, path, _ := strings.Cut(rest, "/")
	const unlikely = "grail-route-list"
	parts := strings.Split(strings.TrimSuffix(path, "{$}"), "/")
	for i, part := range parts {
		if strings.HasPrefix(part, "{") {
			part = unlikely
		} else if plain, err := url.PathUnescape(part); err == nil {
			part = plain
		}
		parts[i] = url.PathEscape(part)
	}
	address := "/" + strings.Join(parts, "/")
	if strings.HasSuffix(rest, "/") {
		address += unlikely // {$} can take the subtree's own address.
	}
	target, err := url.Parse(address)
	if err != nil {
		return nil
	}
	h, found := mux.Handler(&http.Request{Method: method, Host: host, URL: target})
	if found != pattern {
		return nil
	}
	return h
}
