package trpcgo

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/fsutil"
	"github.com/befabri/trpcgo/internal/gojson"
	"github.com/befabri/trpcgo/internal/typemap"
)

// GenerateTS writes TypeScript type definitions for all registered procedures.
// Procedures must be registered via the top-level functions (Query, Mutation, etc.)
// to have type information available.
func (r *Router) GenerateTS(outputPath string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()

	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}

	// Convert registered procedures (reflect types) to codegen entries.
	program, err := typemap.CompileValidation(r.opts.zodValidation)
	if err != nil {
		return fmt.Errorf("compiling Zod validation: %w", err)
	}
	procs, defs := r.convertProcedures(program)

	if err := fsutil.AtomicWriteFile(outputPath, 0o644, func(w io.Writer) error {
		return codegen.WriteAppRouter(w, procs, defs)
	}); err != nil {
		return fmt.Errorf("writing TypeScript output: %w", err)
	}
	return nil
}

// GenerateZod writes Zod validation schemas for all registered procedure
// input types. Uses the same reflect-based type information as GenerateTS,
// enriched with Go kind and validate tag metadata.
//
// If no procedures have typed inputs (all void), no file is written and
// nil is returned. Use WithZodMini to switch to zod/mini functional syntax.
func (r *Router) GenerateZod(outputPath string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()

	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}

	program, err := typemap.CompileValidation(r.opts.zodValidation)
	if err != nil {
		return fmt.Errorf("compiling Zod validation: %w", err)
	}
	procs, defs := r.convertProcedures(program)

	style := typemap.ZodStandard
	if r.opts.zodMini {
		style = typemap.ZodMini
	}

	var buf bytes.Buffer
	if err := codegen.WriteZodSchemas(&buf, procs, defs, style, codegen.ZodOptions{AllowUnknownFields: !r.opts.strictInput, Validation: program}); err != nil {
		return fmt.Errorf("generating Zod schemas: %w", err)
	}

	// No input needs a schema, so a stale module must not outlive the router.
	if buf.Len() == 0 {
		if _, err := fsutil.RemoveIfExists(outputPath); err != nil {
			return fmt.Errorf("removing stale Zod file: %w", err)
		}
		return nil
	}

	if err := fsutil.AtomicWriteFile(outputPath, 0o644, func(w io.Writer) error {
		_, err := buf.WriteTo(w)
		return err
	}); err != nil {
		return fmt.Errorf("writing Zod output: %w", err)
	}
	return nil
}

// convertProcedures converts reflect-based procedure registrations to
// codegen ProcEntry and typemap TypeDef slices.
func (r *Router) convertProcedures(validation *typemap.ValidationProgram) ([]codegen.ProcEntry, []typemap.TypeDef) {
	type procInfo struct {
		path       string
		typ        ProcedureType
		inputType  reflect.Type
		outputType reflect.Type
	}
	var procs []procInfo
	for path, proc := range r.procedures {
		if proc.outputType == nil {
			continue
		}
		procs = append(procs, procInfo{path, proc.typ, proc.inputType, proc.outputType})
	}
	slices.SortFunc(procs, func(a, b procInfo) int { return cmp.Compare(a.path, b.path) })

	defs := newReflectDefs(validation)

	var entries []codegen.ProcEntry
	for _, p := range procs {
		var input typemap.Type = typemap.Prim{Name: "void"}
		if p.inputType != nil {
			input = defs.tree(p.inputType)
		}
		output := reflectProcedureOutput(p.typ, p.outputType, defs)
		entries = append(entries, codegen.ProcEntry{
			Path: p.path, Input: input, Output: output,
			ProcType: string(p.typ),
		})
	}

	display := resolveDisplayNames(defs)

	for i := range entries {
		p := &entries[i]
		p.Input = typemap.ResolveType(p.Input, display)
		p.Output = typemap.ResolveType(p.Output, display)
	}

	typeDefs := make([]typemap.TypeDef, 0, len(defs.byKey))
	for _, def := range defs.byKey {
		typeDefs = append(typeDefs, typemap.ResolveTypeDef(*def, display))
	}
	slices.SortFunc(typeDefs, func(a, b typemap.TypeDef) int { return cmp.Compare(a.Name, b.Name) })

	return entries, typeDefs
}

// reflectDefs holds the named definitions collected in one generation run,
// keyed by package path and type name, and the types being converted or
// described within the definition currently being resolved.
type reflectDefs struct {
	byKey      map[string]*typemap.TypeDef
	describing map[reflect.Type]bool
	withRules  map[reflect.Type]bool      // which structs hold validate rules
	validation *typemap.ValidationProgram // compiled Zod configuration, or nil
}

func newReflectDefs(validation *typemap.ValidationProgram) *reflectDefs {
	return &reflectDefs{byKey: make(map[string]*typemap.TypeDef), describing: make(map[reflect.Type]bool), withRules: make(map[reflect.Type]bool), validation: validation}
}

// definitionScope gives a definition's fields a fresh record of the types in
// progress and returns the function that restores the enclosing record.
// Definitions are resolved once and cached, so their metadata must not
// depend on which reference happened to reach them first.
func (d *reflectDefs) definitionScope() (restore func()) {
	describing := d.describing
	d.describing = make(map[reflect.Type]bool)
	return func() { d.describing = describing }
}

func reflectProcedureOutput(typ ProcedureType, output reflect.Type, defs *reflectDefs) typemap.Type {
	if typ == ProcedureSubscription {
		t := output
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		// httpSubscriptionLink wraps only the top-level stream item as { id, data }.
		if t.PkgPath() == "github.com/befabri/trpcgo" && strings.HasPrefix(t.Name(), "TrackedEvent[") {
			if field, ok := t.FieldByName("Data"); ok {
				return typemap.SubscriptionEvent(defs.tree(field.Type))
			}
		}
	}
	return defs.tree(output)
}

var reflectKindTS = map[reflect.Kind]string{
	reflect.String:  "string",
	reflect.Bool:    "boolean",
	reflect.Int:     "number",
	reflect.Int8:    "number",
	reflect.Int16:   "number",
	reflect.Int32:   "number",
	reflect.Int64:   "number",
	reflect.Uint:    "number",
	reflect.Uint8:   "number",
	reflect.Uint16:  "number",
	reflect.Uint32:  "number",
	reflect.Uint64:  "number",
	reflect.Float32: "number",
	reflect.Float64: "number",
}

var reflectKindNames = map[reflect.Kind]string{
	reflect.String:  "string",
	reflect.Bool:    "bool",
	reflect.Int:     "int",
	reflect.Int8:    "int8",
	reflect.Int16:   "int16",
	reflect.Int32:   "int32",
	reflect.Int64:   "int64",
	reflect.Uint:    "uint",
	reflect.Uint8:   "uint8",
	reflect.Uint16:  "uint16",
	reflect.Uint32:  "uint32",
	reflect.Uint64:  "uint64",
	reflect.Float32: "float32",
	reflect.Float64: "float64",
}

// tree maps a reflected type to the type of its JSON representation.
func (d *reflectDefs) tree(t reflect.Type) typemap.Type {
	tree := d.shape(t)
	return typemap.WithGo(tree, d.goInfo(t, tree))
}

func (d *reflectDefs) shape(t reflect.Type) typemap.Type {
	if form := typemap.ReflectForm(t, false); !form.ByKind() {
		return d.ownShape(t, form)
	}
	return d.kindShape(t)
}

// formed returns the type of t, which is no pointer, in a place where
// encoding/json gives its values the form given. It is the formed of the static
// generator: a declaration describes a plain value, and a type that has another
// form where it stands is written out.
func (d *reflectDefs) formed(t reflect.Type, form typemap.JSONForm) typemap.Type {
	if form == typemap.ReflectForm(t, false) {
		return d.shape(t)
	}
	return form.Tree(func() typemap.Type {
		if d.describing[t] {
			return typemap.Prim{Name: "unknown"} // Nothing declares what t holds.
		}
		d.describing[t] = true
		defer delete(d.describing, t)
		switch t.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			return d.container(t)
		case reflect.Struct:
			fields, _, _, refs := typemap.CollectJSONFields(t, reflectFieldAdapter(d), false)
			return typemap.Object{Fields: fields, Refinements: refs}
		}
		return typemap.Prim{Name: cmp.Or(reflectKindTS[t.Kind()], "unknown")}
	})
}

// ownShape returns the type of t, which has a JSON form of its own. A named type
// has a declaration, as a type of its kind without the methods has.
func (d *reflectDefs) ownShape(t reflect.Type, form typemap.JSONForm) typemap.Type {
	if t.Kind() == reflect.Pointer || form != typemap.ReflectForm(t, false) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		return d.formed(t, form)
	}
	composite := slices.Contains([]reflect.Kind{reflect.Struct, reflect.Map, reflect.Slice, reflect.Array}, t.Kind())
	if !composite || t.Name() == "" || strings.Contains(t.Name(), "[") && !form.WrittenByKind {
		return form.Tree(func() typemap.Type { return d.kindShape(t) })
	}
	key := t.PkgPath() + "." + t.Name()
	facts := func(tree typemap.Type) typemap.Type { return typemap.WithGo(tree, d.goInfo(t, tree)) }
	if form.Kind != "" && !form.WrittenByKind {
		// Nothing shows what the type holds, so nothing below it is mapped.
		if d.byKey[key] == nil {
			def := &typemap.TypeDef{ID: key, Name: t.Name(), PkgPath: reflectPkgPath(t), Kind: typemap.TypeDefAlias}
			form.Declare(def, facts)
			def.Alias = def.Read
			d.byKey[key] = def
		}
		return typemap.Ref{ID: key}
	}
	tree := d.kindShape(t)
	if def := d.byKey[key]; def != nil && def.Written == nil && def.Read == nil {
		form.Declare(def, facts)
	}
	return tree
}

// elementTree returns the tree of t as the element of a slice, whose pointer
// methods the encoder calls.
func (d *reflectDefs) elementTree(t reflect.Type) typemap.Type {
	form := typemap.ReflectForm(t, true)
	if form == typemap.ReflectForm(t, false) {
		return d.tree(t)
	}
	return d.formedTree(t, form, form.Kind)
}

// keyTree returns the tree of t as the key of a map.
func (d *reflectDefs) keyTree(t reflect.Type) typemap.Type {
	form := typemap.ReflectKeyForm(t)
	if form.WrittenByKind && reflectKindTS[t.Kind()] == "" {
		form = typemap.JSONForm{Kind: typemap.KindText} // Go reads such a key and cannot write it.
	}
	if form == typemap.ReflectForm(t, false) || typemap.ReflectWellKnownKind(t) == "time.Time" {
		return d.tree(t)
	}
	return d.formedTree(t, form, cmp.Or(form.Kind, reflectBasicKind(t)))
}

// formedTree is formed with the Go facts of t, whose kind is the one given
// unless that is "".
func (d *reflectDefs) formedTree(t reflect.Type, form typemap.JSONForm, kind string) typemap.Type {
	tree := d.formed(t, form)
	info := d.goInfo(t, tree)
	if kind != "" {
		info.GoKind = kind
	}
	return typemap.WithGo(tree, info)
}

// kindShape is shape for a type that encoding/json writes and reads by its
// kind.
func (d *reflectDefs) kindShape(t reflect.Type) typemap.Type {
	if reflectPointsNowhere(t) {
		return typemap.Prim{Name: "unknown"}
	}
	pointer := t.Kind() == reflect.Pointer
	for t.Kind() == reflect.Pointer {
		if t.Name() != "" && reflectLeadsTo(t.Elem(), t, make(map[reflect.Type]bool)) {
			key := t.PkgPath() + "." + t.Name()
			if d.byKey[key] == nil {
				resolveAliasDefTS(t, key, d)
			}
			return typemap.Ref{ID: key}
		}
		t = t.Elem()
	}
	if pointer && !typemap.ReflectForm(t, false).ByKind() {
		return d.formed(t, typemap.JSONForm{})
	}
	if ts := typemap.ReflectWellKnownTS(t); ts != "" {
		return typemap.Prim{Name: ts}
	}
	if ts := reflectKindTS[t.Kind()]; ts != "" {
		return typemap.Prim{Name: ts}
	}
	key := t.PkgPath() + "." + t.Name()
	switch t.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		if t.Name() == "" {
			return d.container(t)
		}
		if d.byKey[key] == nil {
			resolveAliasDefTS(t, key, d)
		}
	case reflect.Struct:
		if t.Name() == "" {
			fields, _, _, refs := typemap.CollectJSONFields(t, reflectFieldAdapter(d), false)
			return typemap.Object{Fields: fields, Refinements: refs}
		}
		if d.byKey[key] == nil {
			resolveStructDefTS(t, reflectTypeName(t), key, d)
		}
	default:
		return typemap.Prim{Name: "unknown"}
	}
	return typemap.Ref{ID: key}
}

// reflectPointsNowhere reports whether t leads to pointers alone, such as
// type P *P.
func reflectPointsNowhere(t reflect.Type) bool {
	seen := make(map[reflect.Type]bool)
	for ; t.Kind() == reflect.Pointer; t = t.Elem() {
		if seen[t] {
			return true
		}
		seen[t] = true
	}
	return false
}

// reflectLeadsTo reports whether writing t out reaches target. It is the
// leadsTo of the static generator: a type with a declaration ends the search.
func reflectLeadsTo(t, target reflect.Type, seen map[reflect.Type]bool) bool {
	if t == target {
		return true
	}
	if seen[t] || t.Name() != "" && t.Kind() != reflect.Pointer {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Map:
		return reflectLeadsTo(t.Key(), target, seen) || reflectLeadsTo(t.Elem(), target, seen)
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return reflectLeadsTo(t.Elem(), target, seen)
	case reflect.Struct:
		for _, field := range typemap.FieldTypes(t, reflectFieldAdapter(nil)) {
			if reflectLeadsTo(field, target, seen) {
				return true
			}
		}
	}
	return false
}

func (d *reflectDefs) container(t reflect.Type) typemap.Type {
	if t.Kind() == reflect.Pointer {
		return d.shape(t.Elem())
	}
	if t.Kind() == reflect.Map {
		return typemap.Record{Key: d.keyTree(t.Key()), Value: d.tree(t.Elem())}
	}
	if gojson.IsBytes(t) {
		return typemap.Prim{Name: "string"}
	}
	if t.Kind() == reflect.Slice {
		return typemap.Array{Elem: d.elementTree(t.Elem())}
	}
	return typemap.Array{Elem: d.tree(t.Elem())}
}

// resolveStructDefTS registers a struct type as a TypeScript interface definition.
func resolveStructDefTS(t reflect.Type, name, key string, defs *reflectDefs) {
	d := &typemap.TypeDef{ID: key, Name: name, PkgPath: reflectPkgPath(t)}
	defs.byKey[key] = d
	defer defs.definitionScope()()
	d.Fields, d.Bases, d.ExtendsAt, d.Refinements = typemap.CollectJSONFields(t, reflectFieldAdapter(defs), true)
}

// resolveAliasDefTS registers a named slice, array or map. The definition is
// registered before its body is expanded, so recursive references stay named.
func resolveAliasDefTS(t reflect.Type, key string, defs *reflectDefs) {
	d := &typemap.TypeDef{ID: key, Name: reflectTypeName(t), PkgPath: reflectPkgPath(t), Kind: typemap.TypeDefAlias}
	defs.byKey[key] = d
	defer defs.definitionScope()()
	defs.describing[t] = true
	body := defs.container(t)
	d.Alias = typemap.WithGo(body, defs.goInfo(t, body))
}

func reflectFieldAdapter(defs *reflectDefs) typemap.FieldAdapter[reflect.Type] {
	adapter := typemap.FieldAdapter[reflect.Type]{
		Fields: func(t reflect.Type) []typemap.EmbeddedField[reflect.Type] {
			fields := make([]typemap.EmbeddedField[reflect.Type], t.NumField())
			for i := range fields {
				f := t.Field(i)
				fields[i] = typemap.EmbeddedField[reflect.Type]{Type: f.Type, Name: f.Name, Tag: string(f.Tag), Exported: f.IsExported(), Embedded: f.Anonymous}
			}
			return fields
		},
		Struct: func(t reflect.Type) (reflect.Type, bool, bool) {
			pointer := t.Kind() == reflect.Pointer
			if pointer {
				t = t.Elem()
			}
			return t, t.Kind() == reflect.Struct, pointer
		},
		Declared: func(t reflect.Type) bool { return t.Name() != "" && typemap.ReflectForm(t, false).ByKind() },
		Base:     defs.tree,
		Lookup:   func(t reflect.Type, name string) ([]int, bool) { f, ok := t.FieldByName(name); return f.Index, ok },
		Describe: func(t reflect.Type, index int) typemap.Field {
			f := t.Field(index)
			field := typemap.Field{Tree: typemap.Prim{Go: &typemap.GoInfo{GoKind: reflectGoKind(f.Type), IsPointer: f.Type.Kind() == reflect.Pointer, GoType: f.Type.String()}}}
			if f.Type.Kind() == reflect.Array {
				n := int64(f.Type.Len())
				info := field.Go()
				info.ArrayLen = &n
				field.Tree = typemap.WithGo(field.Tree, info)
			}
			return field
		},
		Map: func(t reflect.Type, index int, name string, omitted bool, tag typemap.TSTypeTag, hasTag bool) typemap.Field {
			return reflectMappedField(t.Field(index), defs, name, omitted, tag, hasTag)
		},
	}
	if defs != nil {
		adapter.Rules = defs.validation.TagRules
	}
	return adapter
}

func reflectMappedField(f reflect.StructField, defs *reflectDefs, jsonName string, omitempty bool, tstag typemap.TSTypeTag, hasTSTag bool) typemap.Field {
	field := typemap.Field{Tree: defs.tree(f.Type)}
	field.Name, field.GoName, field.Optional = jsonName, f.Name, omitempty || f.Type.Kind() == reflect.Pointer
	field.JSONString = typemap.JSONStringOption(string(f.Tag), field.Go().GoKind)
	if field.JSONString && f.Type.Kind() == reflect.Pointer {
		field.JSONString = gojson.QuotesPointer(f.Type.Name() != "", f.Type.Elem().Kind() == reflect.Pointer)
	}
	if field.JSONString {
		field.Tree = typemap.WithGo(typemap.Prim{Name: "string"}, field.Go())
	}
	typemap.ApplyValidation(&field, string(f.Tag), defs.validation)

	typemap.ApplyTSTypeTag(&field, tstag, hasTSTag)

	if doc, ok := typemap.ParseTSDocTag(string(f.Tag)); ok {
		field.Comment = doc
	}

	field.ZodOmit = typemap.ParseZodOmitTag(string(f.Tag))

	return field
}

// resolveDisplayNames computes a mapping from def key (pkgPath.Name) to
// display name. When no collisions exist, display names equal short names;
// otherwise package path segments are prefixed until the names are distinct,
// exactly as the static generator does.
func resolveDisplayNames(defs *reflectDefs) map[string]string {
	return typemap.UniqueTypeNames(slices.Sorted(maps.Keys(defs.byKey)), func(key string) string { return defs.byKey[key].Name }, func(key string) string { return defs.byKey[key].PkgPath })
}

// reflectGoKind returns a Go kind string for Zod type discrimination.
// This mirrors typemap.goKind (which uses go/types) but works with reflect.Type.
// SYNC: when adding well-known types here, update typemap.goKind too.
func reflectGoKind(t reflect.Type) string {
	form := typemap.ReflectForm(t, false)
	if form.Kind != "" {
		return form.Kind
	}
	seen := make(map[reflect.Type]bool)
	for t.Kind() == reflect.Pointer {
		if seen[t] {
			return "unknown" // a pointer type that reaches itself, such as type P *P
		}
		seen[t] = true
		t = t.Elem()
	}

	if kind := typemap.ReflectWellKnownKind(t); kind != "" && form.ByKind() {
		return kind
	}
	return reflectBasicKind(t)
}

// reflectBasicKind returns the kind of a type that is no pointer, whatever
// its methods are.
func reflectBasicKind(t reflect.Type) string {
	if kind := reflectKindNames[t.Kind()]; kind != "" {
		return kind
	}
	switch t.Kind() {
	case reflect.Slice:
		if gojson.IsBytes(t) {
			return "[]byte"
		}
		return "slice"
	case reflect.Array:
		return "array"
	case reflect.Map:
		return "map"
	case reflect.Struct:
		return "struct"
	case reflect.Interface:
		return "interface"
	default:
		return "unknown"
	}
}

func reflectTypeName(t reflect.Type) string {
	name := t.Name()
	if i := strings.IndexByte(name, '['); i >= 0 {
		return typemap.SpecializationName(name[:i], reflectTypeID(t.PkgPath(), name, mainPackagePath()))
	}
	return name
}

// mainPackagePath returns the import path of the program's main package, or
// "main" when the build does not record one. reflect reports a type declared
// in that package under the path "main", while the static generator reads
// its import path, and both have to give the type the same name.
var mainPackagePath = sync.OnceValue(func() string {
	// go run with file arguments builds a package without an import path.
	if info, ok := debug.ReadBuildInfo(); ok && info.Path != "" && info.Path != "command-line-arguments" {
		return info.Path
	}
	return "main"
})

// reflectPkgPath returns the import path of the package that declares t.
func reflectPkgPath(t reflect.Type) string {
	if path := t.PkgPath(); path != "main" {
		return path
	}
	return mainPackagePath()
}

// mainQualifier captures the qualifier of a type or private member from
// package main. It consumes quoted struct tags whole so text inside a tag
// such as "a main.Item b" can never match as a type.
var mainQualifier = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|(?:^|[\[\]*,( ]|\.\.\.)(main)\.[\pL_][\pL\pN_]*`)

// reflectTypeID returns the ID the static generator has for the instantiated
// generic type that reflect names name in the package at pkgPath, given the
// import path of the main package.
func reflectTypeID(pkgPath, name, mainPath string) string {
	if pkgPath == "main" {
		pkgPath = mainPath
	}
	if mainPath == "main" {
		return pkgPath + "." + name
	}
	var id strings.Builder
	id.WriteString(pkgPath + ".")
	rest := 0
	for _, match := range mainQualifier.FindAllStringSubmatchIndex(name, -1) {
		if match[2] < 0 {
			continue // quoted tag
		}
		// An import path may itself start with main., as main.example.com/lib
		// does. A type or method ends at a delimiter instead.
		if end := match[1]; end < len(name) && strings.IndexByte("[],(); }", name[end]) < 0 {
			continue
		}
		id.WriteString(name[rest:match[2]])
		id.WriteString(mainPath)
		rest = match[3]
	}
	id.WriteString(name[rest:])
	return id.String()
}

func (d *reflectDefs) goInfo(t reflect.Type, tree typemap.Type) typemap.GoInfo {
	info := typemap.GoInfo{Equality: typemap.DescribeReflectEquality(t), GoKind: reflectGoKind(t), ValidatorKind: typemap.ReflectValidatorKind(t), IsPointer: t.Kind() == reflect.Pointer}
	if reflectPointsNowhere(t) {
		return info
	}
	closed := false
	for t.Kind() == reflect.Pointer {
		if t.Name() != "" && d.describing[t] {
			closed = true
		} else if t.Name() != "" {
			d.describing[t] = true
			defer delete(d.describing, t)
		}
		t = t.Elem()
	}
	info.GoType = t.String()
	if typemap.ByMethod(info.GoKind) {
		return info // Nothing outside its methods knows what it holds.
	}
	if info.GoKind == "struct" {
		info.HasRules = typemap.ReflectHasRules(t, reflectFieldAdapter(nil), func(t reflect.Type) []string {
			path := reflectPkgPath(t)
			return []string{t.Name(), path + "." + t.Name(), reflectTypeName(t)}
		}, d.validation, d.withRules)
	}
	if t.Kind() == reflect.Array {
		n := int64(t.Len())
		info.ArrayLen = &n
		info.UnknownZero = typemap.ReflectUnknownZero(t.Elem(), reflectFieldAdapter(nil))
	}
	if _, named := typemap.Validated(tree).(typemap.Ref); named && !closed && !d.describing[t] {
		d.describing[t] = true
		defer delete(d.describing, t)
		switch t.Kind() {
		case reflect.Map:
			info.Key = d.keyTree(t.Key())
			info.Element = d.tree(t.Elem())
		case reflect.Array:
			info.Element = d.tree(t.Elem())
		case reflect.Slice:
			if info.GoKind != "[]byte" {
				info.Element = d.elementTree(t.Elem())
			}
		}
	}
	return info
}
