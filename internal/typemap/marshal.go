package typemap

import (
	"encoding/json"
	"go/types"
	"reflect"
	"slices"
	"time"

	"github.com/befabri/trpcgo/internal/gojson"
)

// The Go kinds of a type with a JSON form of its own. Only its methods know
// which strings or which JSON it accepts.
const (
	KindText = "text" // a string
	KindJSON = "json" // any JSON
)

// ByMethod reports whether kind is that of a value that only a method of its
// type reads.
func ByMethod(kind string) bool { return kind == KindText || kind == KindJSON }

// A JSONForm says how the generated files describe a type with a JSON form of
// its own. TypeScript describes what Go sends, and the schema what Go reads.
type JSONForm struct {
	// Kind is KindText or KindJSON, or "" for a value that Go reads by its
	// kind.
	Kind string
	// Written is the TypeScript type of what Go sends where the type that
	// the schema validates is another one, or "".
	Written string
	// WrittenByKind reports that Go sends the value by its kind and that a
	// method reads it.
	WrittenByKind bool
}

// ByKind reports whether the type has no form of its own.
func (f JSONForm) ByKind() bool { return f == JSONForm{} }

// Tree returns the type of a value of form f. byKind returns the type the
// value has by its kind.
func (f JSONForm) Tree(byKind func() Type) Type {
	var t Type
	switch f.Kind {
	case KindText:
		t = Prim{Name: "string"}
	case KindJSON:
		t = Prim{Name: "unknown"}
	default:
		t = byKind()
	}
	switch {
	case f.WrittenByKind:
		written := "unknown"
		if prim, ok := byKind().(Prim); ok {
			written = prim.Name
		}
		return Opaque{Source: written, Actual: t, Sent: true}
	case f.Written != "":
		return Opaque{Source: f.Written, Actual: t, Sent: true}
	}
	return t
}

// Declare adds the sides of form f to the declaration d of a type, which
// describes its kind. facts returns t with the Go facts of the type.
func (f JSONForm) Declare(d *TypeDef, facts func(t Type) Type) {
	switch f.Kind {
	case KindText:
		d.Read = facts(Prim{Name: "string"})
	case KindJSON:
		d.Read = facts(Prim{Name: "unknown"})
	}
	switch {
	case f.WrittenByKind:
	case f.Written != "":
		d.Written = Prim{Name: f.Written}
	default:
		d.Written = d.Read
	}
}

// ValueForm returns the form of a value whose type has methods. isString
// reports that its kind is a string: a method that writes or reads text
// changes nothing about its form then. addressable is that of
// [gojson.Methods.Sent], and byMethod that of [gojson.DecodesByMethod].
func ValueForm(methods gojson.Methods, isString, addressable, byMethod bool) JSONForm {
	sent, read := methods.Sent(addressable), gojson.ByKind
	if isString && methods.MarshalJSON == gojson.NoMethod {
		sent = gojson.ByKind // a string where the method applies and where not
	}
	if byMethod {
		read = methods.Read()
	}
	return newForm(sent, read, isString)
}

// wellKnownForm returns the form of a type of the standard library that is
// written ts. Both generators know its schema, unless the decoder reads the
// value by its kind behind a defined pointer.
func wellKnownForm(ts string, byMethod bool) JSONForm {
	if byMethod {
		return JSONForm{}
	}
	return JSONForm{Written: ts}
}

// KeyForm is ValueForm for a map key.
func KeyForm(methods gojson.Methods, isString bool) JSONForm {
	return newForm(methods.SentKey(), methods.ReadKey(), isString)
}

func newForm(sent, read gojson.Form, isString bool) JSONForm {
	if isString && sent == gojson.AsText {
		sent = gojson.ByKind
	}
	if isString && read == gojson.AsText {
		read = gojson.ByKind
	}
	// A method that reads any JSON reads what Go sends, and a client of the
	// generated types sends that.
	if read == gojson.AsJSON && sent != gojson.AsJSON {
		read = sent
	}
	var form JSONForm
	switch read {
	case gojson.AsText:
		form.Kind = KindText
	case gojson.AsJSON:
		form.Kind = KindJSON
	}
	if sent != read {
		switch sent {
		case gojson.ByKind:
			form.WrittenByKind = true
		case gojson.AsText:
			form.Written = "string"
		default:
			form.Written = "unknown"
		}
	}
	return form
}

// typesMethods is [gojson.ReflectMethods] for go/types.
func typesMethods(t types.Type) gojson.Methods {
	if _, ok := t.Underlying().(*types.Interface); ok {
		return gojson.Methods{}
	}
	receiver := func(name string, matches func(*types.Signature) bool) gojson.Receiver {
		// A nil package finds exported names alone. A method that only the
		// pointer type has is reported as indirect.
		has := gojson.ValueMethod
		obj, _, indirect := types.LookupFieldOrMethod(t, false, nil, name)
		if obj == nil && indirect {
			has = gojson.PointerMethod
			obj, _, _ = types.LookupFieldOrMethod(t, true, nil, name)
		}
		if method, ok := obj.(*types.Func); ok && matches(method.Signature()) {
			return has
		}
		return gojson.NoMethod
	}
	text := receiver("MarshalText", marshals)
	if gojson.AppendsText {
		text = max(text, receiver("AppendText", appends))
	}
	return gojson.Methods{
		MarshalJSON:   max(receiver("MarshalJSON", marshals), receiver("MarshalJSONTo", takesJSONText("Encoder"))),
		MarshalText:   text,
		UnmarshalJSON: max(receiver("UnmarshalJSON", unmarshals), receiver("UnmarshalJSONFrom", takesJSONText("Decoder"))),
		UnmarshalText: receiver("UnmarshalText", unmarshals),
	}
}

func isByteSlice(t types.Type) bool {
	return types.Identical(t, types.NewSlice(types.Typ[types.Byte]))
}

func isError(t types.Type) bool { return types.Identical(t, types.Universe.Lookup("error").Type()) }

// marshals reports whether s is func() ([]byte, error).
func marshals(s *types.Signature) bool {
	return s.Params().Len() == 0 && s.Results().Len() == 2 && isByteSlice(s.Results().At(0).Type()) && isError(s.Results().At(1).Type())
}

// appends reports whether s is func([]byte) ([]byte, error).
func appends(s *types.Signature) bool {
	return !s.Variadic() && s.Params().Len() == 1 && s.Results().Len() == 2 && isByteSlice(s.Params().At(0).Type()) && isByteSlice(s.Results().At(0).Type()) && isError(s.Results().At(1).Type())
}

// unmarshals reports whether s is func([]byte) error.
func unmarshals(s *types.Signature) bool {
	return !s.Variadic() && s.Params().Len() == 1 && s.Results().Len() == 1 && isByteSlice(s.Params().At(0).Type()) && isError(s.Results().At(0).Type())
}

// takesJSONText reports whether a signature takes a pointer to the
// encoding/json/jsontext type name and returns an error.
func takesJSONText(name string) func(*types.Signature) bool {
	return func(s *types.Signature) bool {
		if s.Params().Len() != 1 || s.Results().Len() != 1 || !isError(s.Results().At(0).Type()) {
			return false
		}
		ptr, ok := types.Unalias(s.Params().At(0).Type()).(*types.Pointer)
		if !ok {
			return false
		}
		named, ok := types.Unalias(ptr.Elem()).(*types.Named)
		return ok && named.Obj().Name() == name && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "encoding/json/jsontext"
	}
}

// typesIsBytes is [gojson.IsBytes] for go/types.
func typesIsBytes(t *types.Slice) bool {
	basic, ok := t.Elem().Underlying().(*types.Basic)
	return ok && basic.Kind() == types.Byte && !typesMethods(t.Elem()).Marshals()
}

// typesDecodesByMethod is [gojson.DecodesByMethod] for t and what its
// pointers lead to.
func typesDecodesByMethod(t types.Type) bool {
	if gojson.MethodsByType {
		return true
	}
	pointed := false
	for {
		t = types.Unalias(t)
		_, named := t.(*types.Named)
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			return named && !pointed
		}
		if !named {
			if _, pointer := ptr.Elem().Underlying().(*types.Pointer); !pointer {
				return true
			}
		}
		pointed, t = true, ptr.Elem()
	}
}

// typesForm returns the form of a value of type t, which may be a pointer.
// addressable reports that a slice holds the value.
func typesForm(t types.Type, addressable bool) JSONForm {
	target := t
	for depth := 0; ; depth++ {
		ptr, ok := target.Underlying().(*types.Pointer)
		if !ok {
			break
		}
		if depth > 100 {
			return JSONForm{} // a pointer to itself
		}
		target, addressable = ptr.Elem(), true
	}
	byMethod := typesDecodesByMethod(t)
	if named, ok := types.Unalias(target).(*types.Named); ok {
		if ts := wellKnownTSTypes[TypeID(named.Obj())]; ts != "" {
			return wellKnownForm(ts, byMethod || ts == "number")
		}
	}
	return ValueForm(typesMethods(target), isStringKind(target), addressable, byMethod)
}

func typesKeyForm(t types.Type) JSONForm { return KeyForm(typesMethods(t), isStringKind(t)) }

func isStringKind(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Info()&types.IsString != 0
}

// pointed returns what the pointers of t lead to, without following an alias
// that is no pointer.
func pointed(t types.Type) types.Type {
	for {
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			return t
		}
		t = ptr.Elem()
	}
}

// formed returns the type of t, which is no pointer, in a place where
// encoding/json gives its values the form given. The declaration of a type
// describes a plain value. The same type can have another form as a map key, as
// the element of a slice or behind a pointer, and is written out there.
func (m *Mapper) formed(t types.Type, form JSONForm, written bool) Type {
	if form == typesForm(t, false) {
		return m.shape(t, written)
	}
	return form.Tree(func() Type {
		t := types.Unalias(t)
		if m.stopsAt(t) {
			return Prim{Name: "unknown"} // Nothing declares what t holds.
		}
		m.describing.Set(t, true)
		defer m.describing.Delete(t)
		tree := m.kindShape(t.Underlying(), written)
		named, ok := t.(*types.Named)
		if !ok || named.TypeArgs().Len() == 0 {
			return expandedFrom(tree, nil)
		}
		// The tags name the parameters of the generic declaration.
		origin := m.kindShape(named.Origin().Underlying(), false)
		return expandedFrom(m.bindTypeArguments(tree, origin, named.Origin().TypeParams(), named.TypeArgs(), genericBody(named)), origin)
	})
}

// target returns the type of what a pointer that goes by its kind points to.
func (m *Mapper) target(t types.Type, written bool) Type {
	switch form := typesForm(t, false); {
	case form.ByKind():
		return m.shape(t, written)
	case isPointer(t):
		return m.kindShape(t, written)
	}
	return m.formed(t, JSONForm{}, written)
}

// ownShape returns the type of t, which has the form given. A named type has a
// declaration, as a type of its kind without the methods has.
func (m *Mapper) ownShape(t types.Type, form JSONForm, written bool) Type {
	target := pointed(t)
	if t != target || form != typesForm(t, false) {
		return m.formed(target, form, written)
	}
	named, ok := target.(*types.Named)
	if !ok || named.TypeArgs().Len()+named.TypeParams().Len() > 0 && !form.WrittenByKind {
		return form.Tree(func() Type { return m.kindShape(target, written) })
	}
	id, name := TypeID(named.Obj()), named.Obj().Name()
	meta, known := m.metas[id]
	_, basic := named.Underlying().(*types.Basic)
	if basic && !known {
		return form.Tree(func() Type { return m.kindShape(target, written) })
	}
	facts := func(t Type) Type { return WithGo(t, m.goInfo(named, t)) }
	if form.Kind != "" && !form.WrittenByKind && !(basic && len(meta.ConstValues) > 0) {
		// Nothing shows what the type holds, so nothing below it is mapped.
		if !m.seen[id] {
			m.seen[id] = true
			def := TypeDef{ID: id, PkgPath: pkgPath(named.Obj()), PkgName: pkgName(named.Obj()), Name: name, Kind: TypeDefAlias, Comment: meta.Comment}
			form.Declare(&def, facts)
			def.Alias = def.Read
			m.defs[id] = def
		}
		return m.ref(id, name)
	}
	tree := m.kindShape(named, written)
	ref, ok := tree.(Ref)
	if !ok {
		return form.Tree(func() Type { return tree })
	}
	// A type in progress gets its sides where it was first asked for.
	if def, done := m.defs[id]; done && def.Written == nil && def.Read == nil {
		form.Declare(&def, facts)
		m.defs[id] = def
	}
	if instance, ok := m.specializations[InstanceID(named)]; ok && instance.args != nil && instance.Read == nil {
		form.Declare(&instance.TypeDef, facts)
		m.specializations[InstanceID(named)] = instance
	}
	return ref
}

// elementTree returns the tree of t as the element of a slice, whose pointer
// methods the encoder calls.
func (m *Mapper) elementTree(t types.Type, written bool) Type {
	form := typesForm(t, true)
	if form == typesForm(t, false) {
		if written {
			return m.argument(t)
		}
		return m.Tree(t)
	}
	return m.formedTree(t, form, form.Kind, written)
}

// keyTree returns the tree of t as the key of a map.
func (m *Mapper) keyTree(t types.Type, written bool) Type {
	form := typesKeyForm(t)
	if form.WrittenByKind && !scalarKey(t) {
		form = JSONForm{Kind: KindText} // Go reads such a key and cannot write it.
	}
	if form == typesForm(t, false) || wellKnownKey(t) {
		if written {
			return m.argument(t)
		}
		return m.Tree(t)
	}
	kind := form.Kind
	if kind == "" {
		kind = basicKind(t)
	}
	return m.formedTree(t, form, kind, written)
}

// formedTree is formed with the Go facts of t, whose kind is the one given
// unless that is "".
func (m *Mapper) formedTree(t types.Type, form JSONForm, kind string, written bool) Type {
	tree := m.formed(t, form, written)
	info := m.goInfo(t, tree)
	if kind != "" {
		info.GoKind = kind
	}
	if tree = WithGo(tree, info); written {
		return Public(tree)
	}
	return tree
}

func scalarKey(t types.Type) bool {
	_, basic := t.Underlying().(*types.Basic)
	return basic
}

// wellKnownKey reports whether t is time.Time, whose text the schema knows.
func wellKnownKey(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	return ok && TypeID(named.Obj()) == "time.Time"
}

// ReflectForm is typesForm for reflection.
func ReflectForm(t reflect.Type, addressable bool) JSONForm {
	target, pointed, byMethod := t, false, false
	for depth := 0; ; depth++ {
		byMethod = byMethod || gojson.MethodsByType || gojson.DecodesByMethod(target, pointed)
		if target.Kind() != reflect.Pointer {
			break
		}
		if depth > 100 {
			return JSONForm{} // a pointer to itself
		}
		target, pointed, addressable = target.Elem(), true, true
	}
	if ts := ReflectWellKnownTS(target); ts != "" {
		return wellKnownForm(ts, byMethod || ts == "number")
	}
	return ValueForm(gojson.ReflectMethods(target), target.Kind() == reflect.String, addressable, byMethod)
}

// ReflectKeyForm is typesKeyForm for reflection.
func ReflectKeyForm(t reflect.Type) JSONForm {
	return KeyForm(gojson.ReflectMethods(t), t.Kind() == reflect.String)
}

// Well-known reflect types are compared by identity rather than by package
// path and name: since Go 1.27 json.RawMessage is an alias of jsontext.Value,
// so its reflect.Type reports the jsontext package. Identity comparison is
// correct on every toolchain and also covers direct jsontext.Value usage.
var reflectWellKnown = map[reflect.Type]struct{ ts, kind string }{
	reflect.TypeFor[time.Time]():       {"string", "time.Time"},
	reflect.TypeFor[json.RawMessage](): {"unknown", "json.RawMessage"},
	reflect.TypeFor[json.Number]():     {"number", "json.Number"},
}

// ReflectWellKnownTS returns the TypeScript type of a type of the standard
// library whose schema the generator knows, or "".
func ReflectWellKnownTS(t reflect.Type) string { return reflectWellKnown[t].ts }

// ReflectWellKnownKind returns the Go kind of such a type, or "".
func ReflectWellKnownKind(t reflect.Type) string { return reflectWellKnown[t].kind }

// unknownZero reports whether the Go zero of t holds a string that only the
// methods of its type can write.
func unknownZero[T comparable](t T, fields FieldAdapter[T], kind func(T) string, array func(T) (T, bool)) bool {
	switch kind(t) {
	case KindText:
		return true
	case "array":
		if elem, ok := array(t); ok {
			return unknownZero(elem, fields, kind, array)
		}
	case "struct":
		if _, isStruct, pointer := fields.Struct(t); !isStruct || pointer {
			return false
		}
		return slices.ContainsFunc(FieldTypes(t, fields), func(t T) bool { return unknownZero(t, fields, kind, array) })
	}
	return false
}

func typesUnknownZero(t types.Type) bool {
	return unknownZero(t, structFields(), func(t types.Type) string {
		if isPointer(t) {
			return ""
		}
		return goKind(t)
	}, func(t types.Type) (types.Type, bool) {
		array, ok := t.Underlying().(*types.Array)
		if !ok {
			return nil, false
		}
		return array.Elem(), array.Len() > 0
	})
}

// ReflectUnknownZero is typesUnknownZero for reflection.
func ReflectUnknownZero(t reflect.Type, fields FieldAdapter[reflect.Type]) bool {
	return unknownZero(t, fields, func(t reflect.Type) string {
		if t.Kind() == reflect.Pointer {
			return ""
		}
		if form := ReflectForm(t, false); form.Kind != "" {
			return form.Kind
		}
		return t.Kind().String()
	}, func(t reflect.Type) (reflect.Type, bool) { return t.Elem(), t.Len() > 0 })
}

// typesHoldsPointer reports whether a value of t, whose values Go compares,
// holds a pointer in place.
func typesHoldsPointer(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Pointer, *types.Chan, *types.Interface:
		return true
	case *types.Array:
		return typesHoldsPointer(u.Elem())
	case *types.Struct:
		for field := range u.Fields() {
			if typesHoldsPointer(field.Type()) {
				return true
			}
		}
	}
	return false
}

func reflectHoldsPointer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Chan, reflect.Interface, reflect.UnsafePointer:
		return true
	case reflect.Array:
		return reflectHoldsPointer(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if reflectHoldsPointer(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}
