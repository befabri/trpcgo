package trpcgo

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// StructValidator adapts a validator that accepts only structs, such as
// validator.Struct from go-playground/validator, to every typed input root.
//
// The returned function validates each struct value reachable from the input
// through pointers, interfaces, slices, arrays, and map values, so a []Item
// root validates every element and a map[string]*Item root validates every
// non-nil value. Structs are passed as they are found: a *Item root reaches
// validate as the pointer, even when it is nil, so validate.Struct rejects a
// JSON null or absent input as it does when called directly. A nil pointer
// inside a collection is skipped, as validator skips a nil pointer field that
// has no required rule. Primitive roots and time.Time values, which validator
// refuses as roots and never enters as fields, are never passed to validate.
// Every other struct is, including one that decodes itself through
// json.Unmarshaler or encoding.TextUnmarshaler. Errors from several values are
// joined, each prefixed with its path such as [2] or ["key"], and remain
// visible to errors.As. Validation stops at the hundredth failing value, with
// a last error that says so.
func StructValidator(validate func(any) error) func(any) error {
	return func(input any) error {
		w := structWalker{validate: validate, visiting: make(map[valueIdentity]bool)}
		w.walk(reflect.ValueOf(input))
		return errors.Join(w.errs...)
	}
}

// maxStructErrors is how many failing values StructValidator reports. A
// client decides how many values an input holds, and every error keeps what
// the validator returned for its value.
const maxStructErrors = 100

// structWalker walks a value depth first on a stack of its own: recursion
// would let a client grow the goroutine's stack by megabytes with an input
// nested ten thousand levels deep.
type structWalker struct {
	validate func(any) error
	visiting map[valueIdentity]bool
	frames   []walkFrame
	path     []pathStep // from the root to the value being walked
	errs     []error
}

// walkFrame is a container being walked: the elements of a slice or array,
// the values of a map in key order, or the value a pointer points to.
type walkFrame struct {
	container reflect.Value
	entries   []mapEntry // a map's values, sorted by key
	size      int
	next      int
	base      int  // the length of the path to the container
	visiting  bool // whether the container added its identity to visiting
}

type mapEntry struct {
	key   string
	value reflect.Value
}

// pathStep leads to a list element by its index, or to a map value by its
// key when index is negative.
type pathStep struct {
	index int
	key   string
}

// valueIdentity identifies a pointer, map, or slice on the current walk path.
// Length distinguishes a slice from its prefix sub-slices, which share storage.
type valueIdentity struct {
	pointer uintptr
	typ     reflect.Type
	length  int
}

func identity(v reflect.Value) valueIdentity {
	id := valueIdentity{pointer: v.Pointer(), typ: v.Type()}
	if v.Kind() == reflect.Slice {
		id.length = v.Len()
	}
	return id
}

var timeType = reflect.TypeFor[time.Time]()

// timeLike reports whether validator treats a struct type as a time.Time
// value: it rejects such a root and compares, rather than enters, such a field.
func timeLike(t reflect.Type) bool {
	return t.ConvertibleTo(timeType)
}

// walk validates the structs reachable from root.
func (w *structWalker) walk(root reflect.Value) {
	w.visit(root)
	for len(w.frames) > 0 {
		if len(w.errs) == maxStructErrors {
			if slices.ContainsFunc(w.frames, func(f walkFrame) bool { return f.next < f.size }) {
				w.errs = append(w.errs, fmt.Errorf("validation stopped after %d errors", maxStructErrors))
			}
			return
		}
		f := &w.frames[len(w.frames)-1]
		w.path = w.path[:f.base]
		if f.next == f.size {
			if f.visiting {
				delete(w.visiting, identity(f.container))
			}
			w.frames = w.frames[:len(w.frames)-1]
			continue
		}
		i := f.next
		f.next++
		var v reflect.Value
		switch {
		case f.container.Kind() == reflect.Pointer:
			v = f.container.Elem()
		case f.container.Kind() == reflect.Map:
			w.path = append(w.path, pathStep{index: -1, key: f.entries[i].key})
			v = f.entries[i].value
		default:
			w.path = append(w.path, pathStep{index: i})
			v = f.container.Index(i)
		}
		w.visit(v)
	}
}

// visit validates v when it is a struct, or pushes it as a frame when it
// holds values to walk. w.path leads to v.
func (w *structWalker) visit(v reflect.Value) {
	for v.IsValid() && v.Kind() == reflect.Interface && !v.IsNil() {
		v = v.Elem()
	}
	if !v.IsValid() || !v.CanInterface() {
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		if !timeLike(v.Type()) {
			w.call(v)
		}
	case reflect.Pointer:
		if elem := v.Type().Elem(); elem.Kind() == reflect.Struct {
			// A nil root reaches validate, which rejects it as validate.Struct
			// does. A nil element is absent, as a nil pointer field is.
			if !timeLike(elem) && (!v.IsNil() || len(w.path) == 0) {
				w.call(v)
			}
			return
		}
		if !v.IsNil() {
			w.enter(v, 1, nil)
		}
	case reflect.Slice, reflect.Array:
		w.enter(v, v.Len(), nil)
	case reflect.Map:
		// Values are walked in the order of their keys as fmt prints them, so
		// the joined errors keep one order.
		entries := make([]mapEntry, 0, v.Len())
		for iter := v.MapRange(); iter.Next(); {
			entries = append(entries, mapEntry{fmt.Sprint(iter.Key().Interface()), iter.Value()})
		}
		slices.SortFunc(entries, func(a, b mapEntry) int { return strings.Compare(a.key, b.key) })
		w.enter(v, len(entries), entries)
	}
}

// enter pushes container, which holds size values, unless it is already on
// the current path. JSON-decoded values are acyclic; the check keeps
// hand-built inputs from looping forever. Arrays are values, never shared.
func (w *structWalker) enter(container reflect.Value, size int, entries []mapEntry) {
	f := walkFrame{container: container, entries: entries, size: size, base: len(w.path)}
	if container.Kind() != reflect.Array {
		id := identity(container)
		if w.visiting[id] {
			return
		}
		w.visiting[id], f.visiting = true, true
	}
	w.frames = append(w.frames, f)
}

func (w *structWalker) call(v reflect.Value) {
	err := w.validate(v.Interface())
	if err == nil {
		return
	}
	if len(w.path) > 0 {
		err = &pathError{path: slices.Clone(w.path), err: err}
	}
	w.errs = append(w.errs, err)
}

// pathError is the validation error of the value at path in the input. It
// spells its text only when asked: a validator's own message is costly to
// build, and most are never read.
type pathError struct {
	path []pathStep
	err  error
}

func (e *pathError) Error() string { return e.pathString() + ": " + e.err.Error() }

func (e *pathError) Unwrap() error { return e.err }

// pathString spells e.path as indexes and quoted keys, such as ["k"][1].
func (e *pathError) pathString() string {
	var b strings.Builder
	for _, step := range e.path {
		b.WriteByte('[')
		if step.index < 0 {
			b.WriteString(strconv.Quote(step.key))
		} else {
			b.WriteString(strconv.Itoa(step.index))
		}
		b.WriteByte(']')
	}
	return b.String()
}
