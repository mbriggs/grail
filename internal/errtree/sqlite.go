package errtree

import (
	"reflect"
	"strings"
)

// SQLiteCode reads a single node. Drivers expose incompatible extended
// code types, so check their defining package before inspecting a field
// or calling a method returning a driver-specific integer.
func SQLiteCode(e error) int {
	if native, ok := e.(interface{ Code() int }); ok {
		return native.Code()
	}
	v := reflect.Indirect(reflect.ValueOf(e))
	if !v.IsValid() || v.Type().Name() != "Error" {
		return 0
	}
	return driverCode(v.Type().PkgPath(), e)
}

func driverCode(pkg string, e error) int {
	v := reflect.Indirect(reflect.ValueOf(e))
	switch pkg {
	case "github.com/ncruces/go-sqlite3":
		method := reflect.ValueOf(e).MethodByName("ExtendedCode")
		if method.IsValid() && method.Type().NumIn() == 0 && method.Type().NumOut() == 1 && method.Type().Out(0).Kind() == reflect.Uint16 {
			return int(method.Call(nil)[0].Convert(reflect.TypeFor[uint16]()).Interface().(uint16))
		}
	case "github.com/mattn/go-sqlite3":
		f := v.FieldByName("ExtendedCode")
		if f.Kind() == reflect.Int {
			return int(f.Int())
		}
	}
	return 0
}

// SQLiteConstraint checks the extended code and the driver's exact diagnostic.
func SQLiteConstraint(e error, code int, diagnostic string) bool {
	if SQLiteCode(e) != code {
		return false
	}
	if _, ok := e.(interface{ Code() int }); ok {
		return code == 787 || strings.HasSuffix(e.Error(), diagnostic+" (2067)")
	}
	if reflect.Indirect(reflect.ValueOf(e)).Type().PkgPath() == "github.com/ncruces/go-sqlite3" {
		return e.Error() == "sqlite3: constraint failed: "+diagnostic
	}
	return e.Error() == diagnostic
}
