package view

import (
	"fmt"
	"html/template"
	"reflect"

	helpers "github.com/mbriggs/grail/helper"
)

var slotType = reflect.TypeFor[helpers.Slot]()

// slotField finds a slot that a component declares as an exported field.
func slotField(t reflect.Type, name string) (reflect.StructField, bool) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return reflect.StructField{}, false
	}
	field, ok := t.FieldByName(name)
	return field, ok && field.IsExported() && field.Type == slotType
}

func slotNames(t reflect.Type) []string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var names []string
	if t.Kind() == reflect.Struct {
		for _, field := range reflect.VisibleFields(t) {
			if field.IsExported() && field.Type == slotType {
				names = append(names, field.Name)
			}
		}
	}
	return names
}

// slot resolves row.Title to the method that fills the field. The template engine
// would copy the field, so take its address from the component.
func (s scope) slot(component value, field reflect.StructField, block bool) (reflect.Method, value) {
	if !block {
		reject("%s is a slot. Fill it with {%% ... do %%}, or read it without parentheses", field.Name)
	}
	if component.typ.Kind() != reflect.Pointer {
		reject("%v must be a pointer before a template can fill its slots", component.typ)
	}
	id := fmt.Sprintf("slot%d", len(s.funcs))
	s.funcs[id] = func(component any) (*helpers.Slot, error) {
		v := reflect.ValueOf(component)
		if v.IsNil() {
			return nil, fmt.Errorf("slot %s: the component is nil", field.Name)
		}
		slot, err := v.Elem().FieldByIndexErr(field.Index)
		if err != nil {
			return nil, fmt.Errorf("slot %s: %w", field.Name, err)
		}
		return slot.Addr().Interface().(*helpers.Slot), nil
	}
	fill, _ := reflect.TypeFor[*helpers.Slot]().MethodByName("FillBlock")
	fill.Name = field.Name // Errors name the slot.
	return fill, value{code: "(" + id + " " + component.code + ")", typ: reflect.TypeFor[*helpers.Slot]()}
}

// yieldedComponent names the component with slots that a helper yields. Anything
// its block writes outside a slot would be lost, so the block reports it.
func yieldedComponent(m reflect.Method, block reflect.Type) string {
	for i := range block.NumIn() {
		t := block.In(i)
		if len(slotNames(t)) == 0 {
			continue
		}
		if t.Kind() != reflect.Pointer {
			reject("%s must yield a pointer to %v, so a template can fill its slots", m.Name, t)
		}
		return t.Elem().String()
	}
	return ""
}

type blockFunc = func(frame, any, ...any) (template.HTML, error)

// nameSlot says which slot failed.
func nameSlot(name string, fill blockFunc) blockFunc {
	return func(outer frame, receiver any, args ...any) (template.HTML, error) {
		html, err := fill(outer, receiver, args...)
		if err != nil {
			err = fmt.Errorf("slot %s: %w", name, err)
		}
		return html, err
	}
}
