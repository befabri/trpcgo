package trpcgo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/befabri/trpcgo/internal/gojson"
)

// Strict input rejects the object members that JSON parsers disagree on:
// a key repeated in one object, whose last copy wins in Go but not in every
// parser, and a key that selects a struct field only because Go ignores its
// case, which a JavaScript layer in front of the server reads as a different
// key. The key __proto__ replaces the prototype of an object that JavaScript
// copies the members into, so only a struct field can have that name. A
// number map key must be spelled as JavaScript writes the number, so
// "01" never names entry 1. A proxy or gateway that inspects the body would
// otherwise judge a different input from the one the handler receives.
//
// Only struct fields fold case, so the check walks the JSON alongside the
// input type: map keys that differ only in case stay distinct entries.

// keyPlan describes where a value of one Go type holds JSON objects and how
// the decoder matches their keys. A nil plan skips the value: it holds no
// object, or a method decodes it.
type keyPlan struct {
	kind     planKind
	elem     *keyPlan            // list elements, map values, or the members no struct field declares
	length   int                 // a fixed array's length, or -1 for a slice
	fields   map[string]*keyPlan // struct members by exact key
	spelling map[string]string   // struct field names by gojson.FoldName, case:strict fields left out
	numbers  reflect.Type        // a map's key type when the decoder parses its keys as numbers, or nil
}

type planKind uint8

const (
	planStruct planKind = iota + 1
	planMap
	planList
	planAny
)

// anyKeys is the plan for a value the decoder skips or decodes into an
// interface, which is checked for repeated keys only.
var anyKeys = &keyPlan{kind: planAny}

// inputKeyPlan returns the plan for an input of type t, which the router
// decodes through a pointer it allocates.
func inputKeyPlan(t reflect.Type) *keyPlan {
	b := planBuilder{plans: make(map[reflect.Type]*keyPlan)}
	return b.value(reflect.PointerTo(t), false)
}

type planBuilder struct {
	plans map[reflect.Type]*keyPlan
	// selfPointer is a pointer type the input decodes through that points
	// only to itself, such as type P *P, or nil.
	selfPointer reflect.Type
}

// value returns the plan for a value of type t that the decoder reaches as a
// field, element or map value, or by following a pointer when pointed is set.
func (b *planBuilder) value(t reflect.Type, pointed bool) *keyPlan {
	var chain []reflect.Type
	for {
		if gojson.DecodesByMethod(t, pointed) {
			return nil
		}
		if t.Kind() != reflect.Pointer {
			break
		}
		if slices.Contains(chain, t) {
			// A pointer type that reaches itself, such as type P *P, never
			// leads to a value that holds keys.
			if b.selfPointer == nil {
				b.selfPointer = t
			}
			return nil
		}
		chain = append(chain, t)
		t, pointed = t.Elem(), true
	}
	return b.shape(t)
}

// shape returns the plan for a value of type t that the decoder decodes by
// its kind.
func (b *planBuilder) shape(t reflect.Type) *keyPlan {
	if plan, ok := b.plans[t]; ok {
		return plan
	}
	var plan *keyPlan
	switch t.Kind() {
	case reflect.Interface:
		if t.NumMethod() == 0 {
			plan = anyKeys
		}
	case reflect.Slice, reflect.Array:
		plan = &keyPlan{kind: planList, length: -1}
		if t.Kind() == reflect.Array {
			plan.length = t.Len()
		}
		b.plans[t] = plan
		// Without an object below, a slice needs no plan and none refers to
		// it. An array keeps one for the elements past its length.
		if plan.elem = b.value(t.Elem(), false); plan.elem == nil && plan.length < 0 {
			plan = nil
		}
	case reflect.Map:
		plan = &keyPlan{kind: planMap}
		if gojson.ParsesMapKey(t.Key()) {
			plan.numbers = t.Key()
		}
		b.plans[t] = plan
		plan.elem = b.value(t.Elem(), false)
	case reflect.Struct:
		plan = &keyPlan{kind: planStruct, fields: make(map[string]*keyPlan), spelling: make(map[string]string)}
		b.plans[t] = plan
		fields := gojson.StructFields(t)
		for _, f := range fields.List {
			if f.ByKind && f.Type.Kind() == reflect.Struct {
				plan.fields[f.Name] = b.shape(f.Type)
			} else {
				plan.fields[f.Name] = b.value(f.Type, false)
			}
			if f.ExactName {
				continue
			}
			folded := gojson.FoldName(f.Name)
			if _, ok := plan.spelling[folded]; !ok {
				plan.spelling[folded] = f.Name
			}
		}
		switch {
		case fields.Fallback == nil:
			// The strict decoder rejects a member no field declares, so one
			// reaches the walk only as a reserved key it never saw.
			plan.elem = anyKeys
		case fields.Fallback.Kind() == reflect.Map:
			plan.elem = b.value(fields.Fallback.Elem(), false)
		}
	}
	b.plans[t] = plan
	return plan
}

// checkInputKeys rejects a repeated key in any object of raw, a number map
// key that JavaScript would write differently, and a key that selects a
// struct field of the input only by folding case, following plan, the input
// type's inputKeyPlan. raw must be JSON the strict decoder has accepted,
// apart from reserved keys it dropped, so the walk can skip over it without
// validating it and stays within the decoder's nesting limit. A value decoded
// by a method is not inspected.
func checkInputKeys(plan *keyPlan, raw []byte) error {
	if plan == nil {
		return nil
	}
	w := keyWalker{data: raw}
	err := w.walk(plan)
	if errors.Is(err, errUnexpectedJSON) {
		return NewError(CodeParseError, "failed to parse input")
	}
	return err
}

// errUnexpectedJSON reports a byte that valid JSON cannot hold where the
// walk found it.
var errUnexpectedJSON = errors.New("unexpected JSON")

// keyWalker reads the keys of valid JSON without allocating for them. It
// keeps the objects and arrays it is inside on a stack of its own: recursion
// would let a client grow the goroutine's stack by megabytes with an input
// nested ten thousand levels deep.
type keyWalker struct {
	data   []byte
	pos    int
	keys   [][]byte   // keys of the objects being read, innermost last
	frames []keyFrame // objects and arrays being read, innermost last
}

// keyFrame is an object or array being read.
type keyFrame struct {
	plan  *keyPlan
	array bool
	read  bool                // whether a member or element has been read
	index int                 // the index of the next array element
	start int                 // where the object's keys begin in keyWalker.keys
	many  map[string]struct{} // replaces a linear search once an object is large
}

// walk reads the value at the read position, following plan.
func (w *keyWalker) walk(plan *keyPlan) error {
	if err := w.value(plan); err != nil {
		return err
	}
	for len(w.frames) > 0 {
		f := &w.frames[len(w.frames)-1]
		w.space()
		if f.read {
			switch c := w.next(); {
			case c == ',':
			case c == ']' && f.array, c == '}' && !f.array:
				w.keys = w.keys[:f.start]
				w.frames = w.frames[:len(w.frames)-1]
				continue
			default:
				return errUnexpectedJSON
			}
		}
		f.read = true
		var member *keyPlan
		if f.array {
			member = f.element()
		} else {
			var err error
			if member, err = w.member(f); err != nil {
				return err
			}
		}
		if err := w.value(member); err != nil {
			return err
		}
	}
	return nil
}

// value moves past a scalar, or into an object or array, following plan.
func (w *keyWalker) value(plan *keyPlan) error {
	w.space()
	if plan == nil {
		return w.skip()
	}
	switch w.peek() {
	case '{':
		w.open(plan, '}')
	case '[':
		w.open(plan, ']')
	default:
		return w.skip()
	}
	return nil
}

// open moves past the bracket that starts an object or array, which ends
// with closer, and pushes it unless it is empty.
func (w *keyWalker) open(plan *keyPlan, closer byte) {
	w.pos++
	if w.space(); w.peek() == closer {
		w.pos++
		return
	}
	w.frames = append(w.frames, keyFrame{plan: plan, array: closer == ']', start: len(w.keys)})
}

// element returns the plan for the next element of the array f.
func (f *keyFrame) element() *keyPlan {
	index := f.index
	f.index++
	switch {
	case f.plan.kind == planAny:
		return f.plan
	case f.plan.kind == planList && f.plan.length >= 0 && index >= f.plan.length:
		// The decoder skips elements past a fixed array's length; like
		// json/v2, the walk still rejects a key repeated in them.
		return anyKeys
	}
	return f.plan.elem
}

// member reads the key of the next member of the object f and the colon
// after it, and returns the plan for its value.
func (w *keyWalker) member(f *keyFrame) (*keyPlan, error) {
	w.space()
	key, err := w.key()
	if err != nil {
		return nil, err
	}
	if f.many != nil {
		if _, ok := f.many[string(key)]; ok {
			return nil, duplicateKeyError(key)
		}
		f.many[string(key)] = struct{}{}
	} else {
		if slices.ContainsFunc(w.keys[f.start:], func(k []byte) bool { return bytes.Equal(k, key) }) {
			return nil, duplicateKeyError(key)
		}
		if w.keys = append(w.keys, key); len(w.keys)-f.start > 16 {
			f.many = make(map[string]struct{}, 2*(len(w.keys)-f.start))
			for _, k := range w.keys[f.start:] {
				f.many[string(k)] = struct{}{}
			}
		}
	}
	plan := f.plan
	member := plan.elem
	if _, declared := plan.fields[string(key)]; !declared && string(key) == "__proto__" {
		return nil, NewError(CodeBadRequest, `key "__proto__" is not allowed in input`)
	}
	switch plan.kind {
	case planAny:
		member = plan
	case planStruct:
		if field, ok := plan.fields[string(key)]; ok {
			member = field
		} else if name, ok := plan.spelling[gojson.FoldName(string(key))]; ok {
			return nil, NewError(CodeBadRequest, fmt.Sprintf("key %s must be spelled %q", gojson.QuoteKey(string(key)), name))
		}
		// Otherwise the decoder accepted an unknown key: a reserved key
		// it never saw, or a member the struct's fallback collects.
	case planMap:
		if plan.numbers != nil && !gojson.IsNumberKey(plan.numbers, string(key)) {
			return nil, numberKeyError(plan.numbers, key)
		}
	}
	if w.space(); w.next() != ':' {
		return nil, errUnexpectedJSON
	}
	return member, nil
}

func duplicateKeyError(key []byte) error {
	return NewError(CodeBadRequest, fmt.Sprintf("duplicate key %s in input", gojson.QuoteKey(string(key))))
}

// numberKeyError returns the error for key, a number map key of type t that
// JavaScript would spell differently, naming that spelling.
func numberKeyError(t reflect.Type, key []byte) error {
	spelling, ok := gojson.NumberKeySpelling(t, string(key))
	if !ok {
		return NewError(CodeBadRequest, fmt.Sprintf("key %s must be a finite number", gojson.QuoteKey(string(key))))
	}
	return NewError(CodeBadRequest, fmt.Sprintf("key %s must be spelled %s", gojson.QuoteKey(string(key)), gojson.QuoteKey(spelling)))
}

// key reads an object key as the decoder unquotes it. A key with an escape
// or invalid UTF-8 is unquoted by encoding/json itself, which replaces an
// unpaired surrogate or invalid byte as it does for any key.
func (w *keyWalker) key() ([]byte, error) {
	start := w.pos
	content, plain, err := w.str()
	if err != nil {
		return nil, err
	}
	if plain || utf8.Valid(content) && !bytes.Contains(content, []byte{'\\'}) {
		return content, nil
	}
	var key string
	if err := json.Unmarshal(w.data[start:w.pos], &key); err != nil {
		return nil, errUnexpectedJSON
	}
	return []byte(key), nil
}

// str reads a string and returns the bytes between its quotes, and whether
// they are ASCII without escapes.
func (w *keyWalker) str() (content []byte, plain bool, err error) {
	if w.next() != '"' {
		return nil, false, errUnexpectedJSON
	}
	start, plain := w.pos, true
	for ; w.pos < len(w.data); w.pos++ {
		switch c := w.data[w.pos]; {
		case c == '"':
			w.pos++
			return w.data[start : w.pos-1], plain, nil
		case c == '\\':
			plain = false
			w.pos++
		case c >= utf8.RuneSelf:
			plain = false
		}
	}
	return nil, false, errUnexpectedJSON
}

// skip moves past one value.
func (w *keyWalker) skip() error {
	depth := 0
	for {
		w.space()
		switch w.peek() {
		case '{', '[':
			depth++
			w.pos++
		case '}', ']':
			depth--
			w.pos++
		case ',', ':':
			w.pos++
		case '"':
			if _, _, err := w.str(); err != nil {
				return err
			}
		default:
			if err := w.literal(); err != nil {
				return err
			}
		}
		if depth <= 0 {
			if depth < 0 {
				return errUnexpectedJSON
			}
			return nil
		}
	}
}

// literal moves past a number, true, false or null.
func (w *keyWalker) literal() error {
	start := w.pos
	for ; w.pos < len(w.data); w.pos++ {
		switch w.data[w.pos] {
		case ',', ':', ']', '}', '"', '[', '{', ' ', '\t', '\n', '\r':
			if w.pos == start {
				return errUnexpectedJSON
			}
			return nil
		}
	}
	if w.pos == start {
		return errUnexpectedJSON
	}
	return nil
}

func (w *keyWalker) space() {
	for w.pos < len(w.data) {
		switch w.data[w.pos] {
		case ' ', '\t', '\n', '\r':
			w.pos++
		default:
			return
		}
	}
}

// peek returns the byte at the read position, or 0 at the end.
func (w *keyWalker) peek() byte {
	if w.pos < len(w.data) {
		return w.data[w.pos]
	}
	return 0
}

// next returns the byte at the read position and moves past it.
func (w *keyWalker) next() byte {
	c := w.peek()
	w.pos++
	return c
}
