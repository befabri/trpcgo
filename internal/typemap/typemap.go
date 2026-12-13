package typemap

import (
	"cmp"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/types/typeutil"

	"github.com/befabri/trpcgo/internal/gojson"
)

// TypeDefKind distinguishes what kind of TypeScript declaration to emit.
type TypeDefKind int

const (
	TypeDefInterface TypeDefKind = iota // export interface Foo { ... }
	TypeDefUnion                        // export type Status = "active" | "inactive"
	TypeDefAlias                        // export type UserRole = string
)

// TypeDef represents a top-level TypeScript type declaration.
type TypeDef struct {
	ID           string // fully-qualified: "github.com/foo/models.User"
	PkgPath      string
	PkgName      string
	Name         string
	Kind         TypeDefKind
	Comment      string // Go doc comment → JSDoc
	TypeParams   []string
	ExtendsAt    []int // Own fields declared before each Extends base; nil places every base first.
	Refinements  []Refinement
	Fields       []Field  // Kind == TypeDefInterface
	UnionMembers []string // Kind == TypeDefUnion (TS-formatted values)

	Underlying      *Field    // Go metadata of a union's or alias's underlying type.
	Specializations []TypeDef // Concrete generic schemas; TypeScript keeps the generic declaration.
	Alias           Type      // Right-hand side of a type alias.
	Bases           []Extend  // Embedded types that the interface extends.
	Instance        Type      // Fully applied generic type of a concrete schema.
	Bounds          []Type    // Constraints by parameter, nil where unconstrained.
	// Expansions holds what the instances of a generic alias stand for, by
	// [Ref.Instance], for those a tstype tag names as an argument: the tag
	// holds the reference alone.
	Expansions map[string]Type
}

// IsStringUnion reports whether this is a non-empty string-literal union.
func (d TypeDef) IsStringUnion() bool {
	return d.Kind == TypeDefUnion && len(d.UnionMembers) > 0 && strings.HasPrefix(d.UnionMembers[0], `"`)
}

// Refinement represents a cross-field validation constraint emitted as .refine().
type Refinement struct {
	Alternatives        []Refinement  // A single OR group, evaluated with one error path.
	ScalarRule          *ValidateRule // Scalar alternative inside a cross-field OR group.
	MissingTarget       bool          // Go field lookup failed; nefield succeeds, other comparisons fail.
	OtherHidden         *Field        // Go target JSON never sets (unexported or json:"-"); compared against its zero value.
	RuleIndex           int           // One-based index in the original validate rules; zero when unspecified.
	Field               string        // JSON name of the constrained field
	Op                  string        // JS comparison operator: ">=", "<=", ">", "<", "===", "!=="
	OtherField          string        // JSON name of the referenced field
	Tag                 string        // original validate tag name
	WhenAnyPresent      []string      // JSON names from the same nil-able embedded pointer as Field; the rule applies only when one is present
	OtherWhenAnyPresent []string      // the same set for OtherField when it comes from a different embedded pointer
}

// Field represents a field in a TypeScript interface.
type Field struct {
	GoName string // Original Go field name, before JSON renaming/promotion.

	ValidationError string // Configuration/tag errors reported before schema output.

	WhenAnyPresent []string // JSON siblings that instantiate the same embedded pointer.

	MapKey     bool // Value is a JSON object key.
	JSONString bool // encoding/json string option for supported scalar kinds.
	Name       string

	Tree Type // Public type, including its schema substitutions.

	Optional          bool
	Readonly          bool           // from tstype:",readonly"
	Required          bool           // from tstype:",required" (overrides optional)
	ValidateOmitempty bool           // validate:"omitempty" — Zod should allow zero values
	Comment           string         // field doc comment → JSDoc
	Validate          []ValidateRule // parsed validate tag rules (before dive)
	ElementValidate   []ValidateRule // parsed validate tag rules after dive (for container elements)

	UnsupportedZod []ValidateRule // validate rules with no Zod equivalent
	InvalidZod     []ValidateRule // validate rules that cannot be emitted safely
	ZodOmit        bool           // zod_omit:"true" — exclude from Zod schema

	// promoted marks a field of an embedded struct, which another
	// declaration wrote.
	promoted bool
}

// Mapper maps Go types to TypeScript types and collects interface definitions.
type Mapper struct {
	validation      *ValidationProgram
	defs            map[string]TypeDef        // key = TypeID (fully-qualified)
	seen            map[string]bool           // key = TypeID (fully-qualified)
	names           map[string]string         // TypeID → short name (for display name resolution)
	metas           map[string]TypeMeta       // AST metadata keyed by TypeID
	resolved        map[string]string         // cached: TypeID → display name
	specializations map[string]specialization // Fully qualified instantiated type → concrete schema definition.

	// expansions holds the generic alias instances a tag names as an
	// argument, by [Ref.Instance], with what each stands for.
	expansions map[string]Ref
	// finished holds the declarations as Defs returns them, until another
	// type is mapped. requested lists the schema copies made for them.
	finished  *definitions
	requested map[string]boundSchema

	// Types being converted or described within the current definition.
	// Recursion through an anonymous struct re-enters them without passing a
	// definition that could stop it; see definitionScope.
	converting *typeutil.Map
	describing *typeutil.Map

	// trees and arguments memoize Tree and argument by the identity of the
	// type, which tells an alias from the type it stands for; see mapped.
	// tested lists the types that the mappings in progress have tested for
	// being in progress. stops counts the tests that stopped a mapping and
	// the reuses of a tree that stopped.
	trees, arguments map[types.Type][]mapped
	tested           []types.Type
	stops            int
}

// mapped is a memoized tree. Mapping stops at a type in progress, so a tree
// that a test stopped is what its mapping returns wherever each type in
// tested is in progress as it was when the mapping began: the tests then give
// the same answers in the same order. progress holds that state by tested
// type. A recursive declaration is in progress for its whole body, and the
// types below it are still mapped once for that body.
//
// A tree that no test stopped lists none and holds everywhere: a type in
// progress around it that its mapping tested would both contain the tree and
// be mapped in full within it.
type mapped struct {
	tree     Type
	tested   []types.Type
	progress []progress
}

// progress tells which records of the current definition hold a type.
type progress uint8

const (
	beingConverted progress = 1 << iota
	beingDescribed
)

var basicKindNames = map[types.BasicKind]string{
	types.String:  "string",
	types.Bool:    "bool",
	types.Int:     "int",
	types.Int8:    "int8",
	types.Int16:   "int16",
	types.Int32:   "int32",
	types.Int64:   "int64",
	types.Uint:    "uint",
	types.Uint8:   "uint8",
	types.Uint16:  "uint16",
	types.Uint32:  "uint32",
	types.Uint64:  "uint64",
	types.Float32: "float32",
	types.Float64: "float64",
}

// Since Go 1.27 json.RawMessage is an alias of encoding/json/jsontext.Value,
// so alias resolution lands on the jsontext entry; the json entry still
// matches the alias by its own name and older toolchains' defined type.
var wellKnownGoKinds = map[string]string{
	"time.Time":                    "time.Time",
	"encoding/json.RawMessage":     "json.RawMessage",
	"encoding/json.Number":         "json.Number",
	"encoding/json/jsontext.Value": "json.RawMessage",
}

var wellKnownTSTypes = map[string]string{
	"time.Time":                    "string",
	"encoding/json.RawMessage":     "unknown",
	"encoding/json/jsontext.Value": "unknown",
	"encoding/json.Number":         "number",
}

// TypeID returns a fully-qualified identifier for a types.Object.
// Unlike types.Object.Id(), this always includes the package path,
// even for exported names.
func TypeID(obj types.Object) string {
	if pkg := obj.Pkg(); pkg != nil {
		return pkg.Path() + "." + obj.Name()
	}
	return obj.Name()
}

// SubscriptionOutputTree maps the envelope httpSubscriptionLink delivers to onData.
func (m *Mapper) SubscriptionOutputTree(t types.Type) Type {
	if payload, ok := trackedEventPayload(t); ok {
		return SubscriptionEvent(m.Tree(payload))
	}
	return m.Tree(t)
}

func SubscriptionEvent(data Type) Type {
	return Object{Fields: []Field{{Name: "id", Tree: Prim{Name: "string"}}, {Name: "data", Tree: data}}}
}

// displayNames maps each TypeID to its display name, as UniqueTypeNames
// assigns them.
func (m *Mapper) displayNames() map[string]string {
	if m.resolved != nil {
		return m.resolved
	}
	m.resolved = UniqueTypeNames(slices.Sorted(maps.Keys(m.names)), func(id string) string { return m.names[id] }, func(id string) string {
		if def, ok := m.defs[id]; ok && def.PkgPath != "" {
			return def.PkgPath
		}
		return strings.TrimSuffix(id, "."+m.names[id])
	})
	return m.resolved
}

// NewMapper creates a Mapper. Pass nil for metas if no AST metadata is available.
func NewMapper(metas map[string]TypeMeta) *Mapper {
	if metas == nil {
		metas = make(map[string]TypeMeta)
	}
	return &Mapper{
		defs:            make(map[string]TypeDef),
		seen:            make(map[string]bool),
		names:           make(map[string]string),
		metas:           metas,
		specializations: make(map[string]specialization),
		expansions:      make(map[string]Ref),
		requested:       make(map[string]boundSchema),
		converting:      new(typeutil.Map),
		describing:      new(typeutil.Map),
		trees:           make(map[types.Type][]mapped),
		arguments:       make(map[types.Type][]mapped),
	}
}

// definitionScope gives a definition's fields a fresh record of the types in
// progress and returns the function that restores the enclosing record.
// Definitions are resolved once and cached, so their metadata must not
// depend on which reference happened to reach them first. A definition is
// stored and not returned, so the trees being mapped around it do not depend
// on the tests its fields made.
func (m *Mapper) definitionScope() (restore func()) {
	converting, describing := m.converting, m.describing
	tested, stops := len(m.tested), m.stops
	m.converting, m.describing = new(typeutil.Map), new(typeutil.Map)
	return func() {
		m.converting, m.describing = converting, describing
		m.tested, m.stops = m.tested[:tested], stops
	}
}

// stopsAt reports whether t is in progress in one of records, which stops
// the mapping that asks. The trees being mapped depend on the answer.
func (m *Mapper) stopsAt(t types.Type, records ...*typeutil.Map) bool {
	m.tested = append(m.tested, t)
	for _, record := range records {
		if record.At(t) != nil {
			m.stops++
			return true
		}
	}
	return false
}

// progress returns the records of the current definition that hold t.
func (m *Mapper) progress(t types.Type) progress {
	var p progress
	if m.converting.At(t) != nil {
		p |= beingConverted
	}
	if m.describing.At(t) != nil {
		p |= beingDescribed
	}
	return p
}

// memoized returns what mapType returns for t, from table where an earlier
// mapping of t holds.
func (m *Mapper) memoized(table map[types.Type][]mapped, t types.Type, mapType func() Type) Type {
hits:
	for _, hit := range table[t] {
		for i, tested := range hit.tested {
			if m.progress(tested) != hit.progress[i] {
				continue hits
			}
		}
		if hit.tested != nil {
			// The caller's tree holds this one, and so stops where it does.
			m.tested = append(m.tested, hit.tested...)
			m.stops++
		}
		return hit.tree
	}
	start, stops := len(m.tested), m.stops
	tree := mapType()
	if m.stops == stops {
		m.tested = m.tested[:start]
		table[t] = append(table[t], mapped{tree: tree})
		return tree
	}
	tested := distinctTypes(m.tested[start:])
	m.tested = append(m.tested[:start], tested...)
	// Every mark set during the mapping is cleared by now, so the records
	// hold the tested types as they did when it began.
	entry := mapped{tree: tree, tested: tested, progress: make([]progress, len(tested))}
	for i, t := range tested {
		entry.progress[i] = m.progress(t)
	}
	table[t] = append(table[t], entry)
	return tree
}

// Only the mapper needs the Go type arguments of an instance.
type specialization struct {
	TypeDef
	args *types.TypeList
}

// Defs returns all collected TypeScript type definitions, sorted by name.
// References use the final display names.
func (m *Mapper) Defs() []TypeDef {
	f := m.finish()
	var result []TypeDef
	for _, id := range slices.Sorted(maps.Keys(f.origins)) {
		d := f.origins[id]
		for _, schema := range f.schemas {
			if strings.HasPrefix(schema.ID, d.ID+"[") {
				d.Specializations = append(d.Specializations, schema)
			}
		}
		slices.SortFunc(d.Specializations, func(a, b TypeDef) int { return cmp.Compare(a.Name, b.Name) })
		// The caller owns what it gets: the next call returns the same.
		result = append(result, ResolveTypeDef(d, nil))
	}
	slices.SortFunc(result, func(a, b TypeDef) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return result
}

// Resolve assigns display names once all reachable types have been collected.
// A reference in tree can name a schema of its own, which Defs returns when
// it is called after Resolve.
func (m *Mapper) Resolve(tree Type) Type {
	f := m.finish()
	resolved, _ := f.references(ResolveType(tree, f.display))
	return resolved
}

// definitions holds the declarations of a mapper as its callers get them:
// with display names, with the tags of each concrete schema bound, and with
// a schema of its own for every reference whose arguments hold bound tags.
type definitions struct {
	display map[string]string
	// origins holds the declarations by ID, and schemas the concrete
	// schemas of generic instances: the specializations and their copies.
	origins, schemas map[string]TypeDef
	// requested records the copies made, for the definitions that replace
	// these when more types are mapped. unchanged maps the ID of a copy no
	// tag reached to the schema it would have copied.
	requested map[string]boundSchema
	unchanged map[string]string
}

// boundSchema is the schema of a generic instance with the tags of one
// reference's arguments.
type boundSchema struct {
	id   string
	args []Type
}

// finish returns the declarations mapped so far.
func (m *Mapper) finish() *definitions {
	if m.finished != nil {
		return m.finished
	}
	// A tag can name a parameter that no field uses. Map its argument
	// before the names are settled.
	for _, id := range slices.Sorted(maps.Keys(m.specializations)) {
		if args := m.specializations[id].args; args != nil {
			for arg := range args.Types() {
				m.Tree(arg)
			}
		}
	}
	f := &definitions{display: m.displayNames(), origins: make(map[string]TypeDef), schemas: make(map[string]TypeDef), requested: m.requested}
	for id, d := range m.defs {
		f.origins[id] = ResolveTypeDef(d, f.display)
	}
	for id, instance := range m.specializations {
		resolved := ResolveTypeDef(instance.TypeDef, f.display)
		if ref, ok := resolved.Instance.(Ref); ok {
			m.bindSpecialization(&resolved, f.origins[ref.ID], instance, f.display)
		}
		f.schemas[id] = resolved
	}
	for instance, ref := range m.expansions {
		origin, declared := f.origins[ref.ID]
		if !declared {
			continue
		}
		if origin.Expansions == nil {
			origin.Expansions = make(map[string]Type)
		}
		origin.Expansions[instance] = ResolveType(ref.Zod, f.display)
		f.origins[ref.ID] = origin
	}
	// The copies are made from schemas whose own references are settled.
	for _, id := range slices.Sorted(maps.Keys(f.schemas)) {
		f.schemas[id] = f.definition(f.schemas[id])
	}
	for _, id := range slices.Sorted(maps.Keys(f.origins)) {
		f.origins[id] = f.definition(f.origins[id])
	}
	for _, key := range slices.Sorted(maps.Keys(m.requested)) {
		f.bound(m.requested[key].id, m.requested[key].args)
	}
	m.finished = f
	return f
}

// A concrete specialization no longer declares its type parameters. Bind
// free uses in its tags before either generator copies fields into another
// declaration, where a name can mean something else.
func (m *Mapper) bindSpecialization(d *TypeDef, origin TypeDef, instance specialization, display map[string]string) {
	var b tagBinder
	b.argument = func(name string) Type {
		if i := slices.Index(origin.TypeParams, name); i >= 0 && name != "_" && instance.args != nil && i < instance.args.Len() {
			return ResolveType(m.tagArgument(m.Tree(instance.args.At(i))), display)
		}
		return nil
	}
	if d.Alias != nil {
		d.Alias = b.bind(d.Alias, origin.Alias)
		d.Underlying.Tree = d.Alias
		return
	}
	d.Fields = b.bind(Object{Fields: d.Fields}, Object{Fields: origin.Fields}).(Object).Fields
	for i, base := range d.Bases {
		if i < len(origin.Bases) {
			d.Bases[i].Base = b.bind(base.Base, origin.Bases[i].Base)
		}
	}
}

// tagArgument returns t as a tag holds an argument, and keeps what each
// generic alias instance in it stands for.
func (m *Mapper) tagArgument(t Type) Type {
	return tagArgument(t, func(instance Ref) {
		if _, kept := m.expansions[instance.Instance]; !kept && instance.Instance != "" {
			m.expansions[instance.Instance] = instance
		}
	})
}

// definition returns d with the schemas its references name.
func (f *definitions) definition(d TypeDef) TypeDef {
	if fields, changed := f.fields(d.Fields); changed {
		d.Fields = fields
	}
	if alias, changed := f.references(d.Alias); changed {
		d.Alias = alias
		if d.Underlying != nil {
			underlying := *d.Underlying
			underlying.Tree = alias
			d.Underlying = &underlying
		}
	}
	for i, base := range d.Bases {
		if tree, changed := f.references(base.Base); changed {
			d.Bases = slices.Clone(d.Bases)
			d.Bases[i].Base = tree
		}
	}
	for instance, expansion := range d.Expansions {
		if tree, changed := f.references(expansion); changed {
			d.Expansions[instance] = tree
		}
	}
	return d
}

func (f *definitions) fields(fields []Field) ([]Field, bool) {
	changed := false
	for i, field := range fields {
		if tree, ok := f.references(field.Tree); ok {
			if !changed {
				fields, changed = slices.Clone(fields), true
			}
			fields[i].Tree = tree
		}
	}
	return fields, changed
}

// references returns t with the schema each reference in it names, and
// whether that differs from t. Two references to one Go instance share its
// schema unless a tag in their arguments is bound: a struct written as a
// type argument inside a generic declaration can name that declaration's
// parameters in its tags, and Go's type does not hold what they are bound
// to. Such a reference names a copy of the schema with its own bindings.
func (f *definitions) references(t Type) (Type, bool) {
	switch n := t.(type) {
	case Opaque:
		actual, changed := f.references(n.Actual)
		n.Actual = actual
		return n, changed
	case Array:
		elem, changed := f.references(n.Elem)
		n.Elem = elem
		return n, changed
	case Record:
		value, changed := f.references(n.Value)
		n.Value = value
		return n, changed
	case Object:
		fields, changed := f.fields(n.Fields)
		n.Fields = fields
		return n, changed
	case Ref:
		changed := false
		zod, concrete := n.Zod.(Ref)
		switch {
		case concrete && !n.Alias && len(zod.Args) == 0 && zod.Zod == nil:
			if bindsTags(n.Args...) {
				transfer := tagTransfer{f: f}
				n, changed = transfer.reference(n, n.Args), true
			}
		case n.Zod != nil:
			if tree, ok := f.references(n.Zod); ok {
				n.Zod, changed = tree, true
			}
		}
		if n.Go != nil && n.Go.hasChildren() {
			info, below := *n.Go, false
			if element, ok := f.references(info.Element); ok {
				info.Element, below = element, true
			}
			if key, ok := f.references(info.Key); ok {
				info.Key, below = key, true
			}
			if info.Inline != nil {
				if fields, ok := f.fields(info.Inline.Fields); ok {
					inline := *info.Inline
					inline.Fields = fields
					info.Inline, below = &inline, true
				}
			}
			if below {
				n.Go, changed = &info, true
			}
		}
		return n, changed
	}
	return t, false
}

// bound returns the ID of the schema that a reference with the arguments
// args names for the instance id: a copy of the instance's schema in which
// the types that came in as arguments have the tags of args. A reference
// whose arguments bind no tag names the instance's own schema, which the
// reflection generator has too.
func (f *definitions) bound(id string, args []Type) string {
	base, declared := f.schemas[id]
	if !declared || !bindsTags(args...) {
		return id
	}
	instance, _ := base.Instance.(Ref)
	origin, declared := f.origins[instance.ID]
	if !declared || len(origin.TypeParams) != len(args) {
		return id
	}
	var key strings.Builder
	key.WriteString(id + "{")
	for _, arg := range args {
		writeTypeKey(&key, arg)
		key.WriteByte(';')
	}
	key.WriteByte('}')
	copyID := key.String()
	if same, decided := f.unchanged[copyID]; decided {
		return same
	}
	if _, exists := f.schemas[copyID]; exists {
		return copyID
	}
	copied := base
	copied.ID = copyID
	copied.Name = strings.TrimSuffix(base.Name, specializationSuffix(id)) + specializationSuffix(copyID)
	instance.Args = args
	copied.Instance = instance
	f.schemas[copyID] = copied // Registered before a recursive body returns here.
	transfer := tagTransfer{f: f, params: origin.TypeParams, args: args}
	transfer.definition(&copied, origin)
	if transfer.tagged == 0 {
		// No tag of the arguments reaches the schema.
		delete(f.schemas, copyID)
		if f.unchanged == nil {
			f.unchanged = make(map[string]string)
		}
		f.unchanged[copyID] = id
		return id
	}
	f.schemas[copyID] = copied
	f.requested[copyID] = boundSchema{id, args}
	return copyID
}

// A tagTransfer gives a part of a generic instance's schema the tags of the
// arguments one reference wrote. The schema was mapped from Go's instance,
// which is the same for every reference. Where the generic declaration has
// a type parameter, the schema has the type that came in as its argument,
// with the tags of whichever reference was mapped first.
type tagTransfer struct {
	f      *definitions
	params []string
	args   []Type
	tagged int // The tags that took an argument.
}

func (x *tagTransfer) definition(d *TypeDef, origin TypeDef) {
	if d.Alias != nil {
		d.Alias = x.instantiated(d.Alias, origin.Alias)
		if d.Underlying != nil {
			underlying := *d.Underlying
			underlying.Tree = d.Alias
			d.Underlying = &underlying
		}
		return
	}
	d.Fields = x.instantiated(Object{Fields: d.Fields}, Object{Fields: origin.Fields}).(Object).Fields
	d.Bases = slices.Clone(d.Bases)
	for i, base := range d.Bases {
		if i < len(origin.Bases) {
			d.Bases[i].Base = x.instantiated(base.Base, origin.Bases[i].Base)
		}
	}
}

// instantiated returns t, a part of the schema, where origin is the same
// part of the generic declaration.
func (x *tagTransfer) instantiated(t, origin Type) Type {
	if param, ok := origin.(Param); ok {
		if i := slices.Index(x.params, param.Name); i >= 0 {
			return x.withTags(t, x.args[i])
		}
		return t
	}
	if origin == nil {
		return t
	}
	switch n := t.(type) {
	case Opaque:
		source, ok := origin.(Opaque)
		if !ok {
			return t
		}
		n.Actual = x.instantiated(n.Actual, source.Actual)
		// A tag of the declaration itself holds the argument of a
		// parameter, which has the tags this reference wrote.
		for name := range n.Arguments {
			if i := slices.Index(x.params, name); i >= 0 && bindsTags(x.args[i]) {
				n.Arguments = maps.Clone(n.Arguments)
				n.Arguments[name] = tagArgument(x.args[i], func(Ref) {})
				x.tagged++
			}
		}
		return n
	case Object:
		source, ok := origin.(Object)
		if !ok || len(source.Fields) != len(n.Fields) {
			return t
		}
		n.Fields = slices.Clone(n.Fields)
		for i, field := range n.Fields {
			n.Fields[i].Tree = x.instantiated(field.Tree, source.Fields[i].Tree)
		}
		return n
	case Array:
		if source, ok := origin.(Array); ok {
			n.Elem = x.instantiated(n.Elem, source.Elem)
		}
		return n
	case Record:
		if source, ok := origin.(Record); ok {
			n.Key, n.Value = x.instantiated(n.Key, source.Key), x.instantiated(n.Value, source.Value)
		}
		return n
	case Ref:
		source, ok := origin.(Ref)
		if !ok || len(source.Args) != len(n.Args) {
			return t
		}
		args := make([]Type, len(n.Args))
		for i, arg := range n.Args {
			args[i] = x.argument(arg, source.Args[i])
		}
		return x.reference(n, args)
	}
	return t
}

// argument returns t, an argument of a reference in the schema, where
// origin is the argument the generic declaration wrote: a type parameter
// there is the argument this transfer has for it.
func (x *tagTransfer) argument(t, origin Type) Type {
	switch source := origin.(type) {
	case Param:
		if i := slices.Index(x.params, source.Name); i >= 0 {
			return x.args[i]
		}
	case Ref:
		if n, ok := t.(Ref); ok && len(n.Args) == len(source.Args) {
			n.Args = slices.Clone(n.Args)
			for i, arg := range n.Args {
				n.Args[i] = x.argument(arg, source.Args[i])
			}
			return n
		}
	case Array:
		if n, ok := t.(Array); ok {
			n.Elem = x.argument(n.Elem, source.Elem)
			return n
		}
	case Record:
		if n, ok := t.(Record); ok {
			n.Key, n.Value = x.argument(n.Key, source.Key), x.argument(n.Value, source.Value)
			return n
		}
	case Object:
		if n, ok := t.(Object); ok && len(n.Fields) == len(source.Fields) {
			n.Fields = slices.Clone(n.Fields)
			for i, field := range n.Fields {
				n.Fields[i].Tree = x.argument(field.Tree, source.Fields[i].Tree)
			}
			return n
		}
	}
	return t
}

// withTags returns t, a type that came in as an argument, with the tags of
// arg: the same type as the reference wrote it.
func (x *tagTransfer) withTags(t, arg Type) Type {
	switch n := t.(type) {
	case Opaque:
		written, ok := arg.(Opaque)
		if !ok {
			return t
		}
		if len(written.Arguments) > 0 {
			n.Arguments = written.Arguments
			x.tagged++
		}
		if written.Actual != nil {
			n.Actual = x.withTags(n.Actual, written.Actual)
		}
		return n
	case Object:
		written, ok := arg.(Object)
		if !ok || len(written.Fields) != len(n.Fields) {
			return t
		}
		n.Fields = slices.Clone(n.Fields)
		for i, field := range n.Fields {
			n.Fields[i].Tree = x.withTags(field.Tree, written.Fields[i].Tree)
		}
		return n
	case Array:
		if written, ok := arg.(Array); ok {
			n.Elem = x.withTags(n.Elem, written.Elem)
		}
		return n
	case Record:
		if written, ok := arg.(Record); ok {
			n.Key, n.Value = x.withTags(n.Key, written.Key), x.withTags(n.Value, written.Value)
		}
		return n
	case Ref:
		if written, ok := arg.(Ref); ok && len(written.Args) == len(n.Args) {
			return x.reference(n, written.Args)
		}
	}
	return t
}

// reference returns the reference n with args for its arguments, and with
// what those arguments give it: the schema it names, what it stands for as
// a generic alias, and the children of a generic collection.
func (x *tagTransfer) reference(n Ref, args []Type) Ref {
	n.Args = args
	if !bindsTags(args...) {
		return n
	}
	origin, declared := x.f.origins[n.ID]
	declared = declared && len(origin.TypeParams) == len(args)
	inner := tagTransfer{f: x.f, params: origin.TypeParams, args: args}
	if zod, ok := n.Zod.(Ref); ok && !n.Alias && len(zod.Args) == 0 && zod.Zod == nil {
		if id := x.f.bound(zod.ID, args); id != zod.ID {
			n.Zod = Ref{ID: id, Name: x.f.schemas[id].Name}
			inner.tagged++
		}
	} else if n.Alias && n.Zod != nil && declared {
		n.Zod = inner.instantiated(n.Zod, origin.Alias)
	}
	if declared && origin.Alias != nil && n.Go != nil && (n.Go.Element != nil || n.Go.Key != nil) {
		info, children := *n.Go, Info(origin.Alias)
		info.Element, info.Key = inner.instantiated(info.Element, children.Element), inner.instantiated(info.Key, children.Key)
		n.Go = &info
	}
	x.tagged += inner.tagged
	return n
}

// trackedEventPayload returns T for a trpcgo.TrackedEvent[T] or a pointer to
// one.
func trackedEventPayload(t types.Type) (types.Type, bool) {
	unwrapped := types.Unalias(t)
	if ptr, ok := unwrapped.(*types.Pointer); ok {
		unwrapped = types.Unalias(ptr.Elem())
	}
	if named, ok := unwrapped.(*types.Named); ok {
		obj := named.Obj()
		if obj.Pkg() != nil && obj.Pkg().Path() == "github.com/befabri/trpcgo" && obj.Name() == "TrackedEvent" && named.TypeArgs().Len() == 1 {
			return named.TypeArgs().At(0), true
		}
	}
	return nil, false
}

// Tree maps t to its public and schema types and collects the declarations it
// references. Later calls return the same tree for the same type, so a caller
// must not write into it; Resolve and Defs return copies.
func (m *Mapper) Tree(t types.Type) Type {
	return m.memoized(m.trees, t, func() Type {
		tree := m.shape(t, false)
		return WithGo(tree, m.goInfo(t, tree))
	})
}

// argument returns Public(m.Tree(t)) without mapping what Public drops: the
// children a schema validates. Those depend on the types in progress around
// t, and every instantiation above a type argument names it again, so
// mapping them here would repeat the types below an open recursion once for
// each state the instantiations above leave them in.
func (m *Mapper) argument(t types.Type) Type {
	return m.memoized(m.arguments, t, func() Type { return Public(m.shape(t, true)) })
}

// distinctTypes returns list without repeated types.
func distinctTypes(list []types.Type) []types.Type {
	seen := make(map[types.Type]bool, len(list))
	var distinct []types.Type
	for _, t := range list {
		if !seen[t] {
			seen[t] = true
			distinct = append(distinct, t)
		}
	}
	return distinct
}

// shape returns the type t is written as. Its children are trees a schema
// validates, or for a type that is only written, arguments.
func (m *Mapper) shape(t types.Type, written bool) Type {
	child := m.Tree
	if written {
		child = m.argument
	}
	switch t := t.(type) {
	case *types.Named:
		return m.namedTree(t, written)
	case *types.Alias:
		return m.aliasTree(t, written)
	case *types.TypeParam:
		return Param{Name: typeScriptIdentifier(t.Obj().Name())}
	case *types.Pointer:
		return m.shape(t.Elem(), written)
	case *types.Slice:
		if basic, ok := types.Unalias(t.Elem()).Underlying().(*types.Basic); ok && basic.Kind() == types.Byte {
			return Prim{Name: "string"}
		}
		return Array{Elem: child(t.Elem())}
	case *types.Array:
		return Array{Elem: child(t.Elem())}
	case *types.Map:
		record := Record{Key: child(t.Key()), Value: child(t.Elem())}
		if named, ok := types.Unalias(t.Key()).(*types.Named); ok && len(m.metas[TypeID(named.Obj())].ConstValues) > 0 {
			record.Partial = true
		}
		return record
	case *types.Basic:
		return Prim{Name: basicToTS(t)}
	case *types.Struct:
		var fields []Field
		refs := m.collectFields(t, &fields, nil, nil)
		return Object{Fields: fields, Refinements: refs}
	}
	return Prim{Name: "unknown"}
}

// ref returns a reference to the declaration id, written name.
func (m *Mapper) ref(id, name string, args ...Type) Ref {
	m.names[id] = name
	m.resolved, m.finished = nil, nil
	return Ref{ID: id, Args: args}
}

// typeArguments returns the type arguments of an instantiation in public
// form. The schema of the instantiation already holds their full trees; a
// second copy doubles the tree at each level of nesting.
func (m *Mapper) typeArguments(list *types.TypeList) []Type {
	var args []Type
	for arg := range list.Types() {
		args = append(args, m.argument(arg))
	}
	return args
}

// A tag is the only part of an expanded type that can still need one of
// its arguments. Look it up on use, as a parameter used nowhere else may
// name a type the generator would otherwise never visit.
func (m *Mapper) bindTypeArguments(t, origin Type, params *types.TypeParamList, args *types.TypeList) Type {
	if args.Len() == 0 {
		return t
	}
	var b tagBinder
	b.argument = func(name string) Type {
		for i := range params.Len() {
			if name != "_" && typeScriptIdentifier(params.At(i).Obj().Name()) == name {
				return m.tagArgument(m.Tree(args.At(i)))
			}
		}
		return nil
	}
	return b.bind(t, origin)
}

func (m *Mapper) namedTree(t *types.Named, written bool) Type {
	obj := t.Obj()
	name := obj.Name()
	id := TypeID(obj)
	if ts := wellKnownTSTypes[id]; ts != "" {
		return Prim{Name: ts}
	}
	underlying := t.Underlying()
	if ptr, ok := underlying.(*types.Pointer); ok {
		// A defined pointer has no declaration to reference. Expand the
		// instantiated target once, stopping at a recursive occurrence.
		if m.stopsAt(t, m.converting) {
			return Prim{Name: "unknown"}
		}
		m.converting.Set(t, true)
		defer m.converting.Delete(t)
		target := m.shape(ptr.Elem(), written)
		if t.TypeArgs().Len() == 0 {
			return expandedFrom(target, nil)
		}
		// The tags of the target are those of the generic declaration, as
		// they are behind a generic alias.
		origin := m.Tree(t.Origin())
		return expandedFrom(m.bindTypeArguments(target, origin, t.Origin().TypeParams(), t.TypeArgs()), origin)
	}
	if t.TypeArgs().Len() > 0 {
		return m.instanceTree(t)
	}
	if _, ok := underlying.(*types.Struct); ok {
		m.resolveStructDef(id, name, t)
		return m.ref(id, name)
	}
	if meta, ok := m.metas[id]; ok {
		if len(meta.ConstValues) > 0 {
			m.registerUnion(id, name, meta, obj)
			return m.ref(id, name)
		}
		if meta.IsAlias {
			m.registerAlias(id, name, underlying, meta, obj)
			return m.ref(id, name)
		}
	}
	switch underlying.(type) {
	case *types.Map, *types.Slice, *types.Array:
		m.registerAlias(id, name, underlying, m.metas[id], obj)
		return m.ref(id, name)
	}
	return m.shape(underlying, written)
}

// A generic alias has no concrete schema of its own. Validate its right-hand
// side. A type that is only written names a declared alias and no more.
func (m *Mapper) aliasTree(t *types.Alias, written bool) Type {
	obj := t.Obj()
	name := obj.Name()
	id := TypeID(obj)
	if ts := wellKnownTSTypes[id]; ts != "" {
		return Prim{Name: ts}
	}
	meta := m.metas[id]
	if t.TypeArgs().Len() > 0 {
		origin := t.Origin()
		if meta.IsAlias {
			m.aliasTree(origin, false)
		}
		if written && meta.IsAlias {
			ref := m.ref(id, name, m.typeArguments(t.TypeArgs())...)
			ref.Alias, ref.Instance = true, aliasInstanceID(t)
			return ref
		}
		declared := m.Tree(origin.Rhs())
		rhs := expandedFrom(m.bindTypeArguments(m.Tree(t.Rhs()), declared, origin.TypeParams(), t.TypeArgs()), declared)
		if !meta.IsAlias {
			return rhs
		}
		ref := m.ref(id, name, m.typeArguments(t.TypeArgs())...)
		ref.Alias, ref.Instance = true, aliasInstanceID(t)
		ref.Zod = rhs
		return ref
	}
	if !meta.IsAlias {
		return expandedFrom(m.shape(t.Rhs(), written), nil)
	}
	m.registerAlias(id, name, t.Rhs(), meta, obj)
	ref := m.ref(id, name)
	if written {
		return ref
	}
	switch rhs := types.Unalias(t).(type) {
	case *types.Pointer, *types.Slice, *types.Array, *types.Map:
		ref.Zod = m.Tree(rhs)
	case *types.Named:
		// An instance with a schema of its own.
		if instance, ok := m.Tree(rhs).(Ref); ok && instance.Zod != nil {
			ref.Zod = instance
		}
	}
	return ref
}

func basicToTS(t *types.Basic) string {
	switch t.Kind() {
	case types.String:
		return "string"
	case types.Bool:
		return "boolean"
	case types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
		types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64,
		types.Float32, types.Float64:
		return "number"
	default:
		return "unknown"
	}
}

// resolveStructDef registers a named struct type as a TypeScript interface.
func (m *Mapper) resolveStructDef(id, name string, named *types.Named) {
	if m.seen[id] {
		return
	}
	m.seen[id] = true
	defer m.definitionScope()()

	var params []string
	if tp := named.TypeParams(); tp != nil {
		for tparam := range tp.TypeParams() {
			params = append(params, typeScriptIdentifier(tparam.Obj().Name()))
		}
	}

	st := named.Underlying().(*types.Struct)
	meta := m.metas[id]
	def := TypeDef{
		ID:         id,
		PkgPath:    pkgPath(named.Obj()),
		PkgName:    pkgName(named.Obj()),
		Name:       name,
		Kind:       TypeDefInterface,
		Comment:    meta.Comment,
		TypeParams: params,
	}
	def.Refinements = m.collectSchemaFields(st, &def.Fields, &def.Bases, &def.ExtendsAt, meta.FieldComments)
	def.Bounds = typeParamBounds(named.TypeParams(), st)
	m.defs[id] = def
}

func (m *Mapper) registerUnion(id, name string, meta TypeMeta, obj types.Object) {
	if m.seen[id] {
		return
	}
	m.seen[id] = true
	defer m.definitionScope()()
	underlying := obj.Type().Underlying()
	params, bounds := declarationTypeParams(obj, underlying)
	m.defs[id] = TypeDef{
		ID:           id,
		PkgPath:      pkgPath(obj),
		PkgName:      pkgName(obj),
		Name:         name,
		Kind:         TypeDefUnion,
		Comment:      meta.Comment,
		UnionMembers: meta.ConstValues,
		Underlying:   m.typeField(underlying),
		TypeParams:   params,
		Bounds:       bounds,
	}
}

func (m *Mapper) registerAlias(id, name string, underlying types.Type, meta TypeMeta, obj types.Object) {
	if m.seen[id] {
		return
	}
	m.seen[id] = true
	defer m.definitionScope()()
	// The underlying type is described on behalf of the named type, so a
	// recursive occurrence stops at its name, as it does in reflection.
	m.describing.Set(obj.Type(), true)
	params, bounds := declarationTypeParams(obj, underlying)
	alias := m.Tree(underlying)
	m.defs[id] = TypeDef{ID: id, PkgPath: pkgPath(obj), PkgName: pkgName(obj), Name: name, Kind: TypeDefAlias, Alias: alias,
		Comment:    meta.Comment,
		Underlying: &Field{Tree: alias},
		TypeParams: params,
		Bounds:     bounds,
	}
}

// declarationTypeParams returns the type parameters a generic named type or
// alias declares, and the TypeScript constraint each needs.
func declarationTypeParams(obj types.Object, underlying types.Type) (names []string, bounds []Type) {
	var params *types.TypeParamList
	switch t := obj.Type().(type) {
	case *types.Named:
		params = t.TypeParams()
	case *types.Alias:
		params = t.TypeParams()
	}
	if params.Len() == 0 {
		return nil, nil
	}
	for param := range params.TypeParams() {
		names = append(names, typeScriptIdentifier(param.Obj().Name()))
	}
	return names, typeParamBounds(params, underlying)
}

func pkgPath(obj types.Object) string {
	if pkg := obj.Pkg(); pkg != nil {
		return pkg.Path()
	}
	return ""
}

func pkgName(obj types.Object) string {
	if pkg := obj.Pkg(); pkg != nil {
		return pkg.Name()
	}
	return ""
}

func (m *Mapper) collectFields(st *types.Struct, fields *[]Field, extends *[]Extend, comments map[int]string) []Refinement {
	return m.collectSchemaFields(st, fields, extends, nil, comments)
}

// Keep a generic alias that declares an anonymous struct. Its parameters
// are in scope in that struct's tags even when its fields are promoted.
func embeddedType(t types.Type) types.Type {
	for {
		a, ok := t.(*types.Alias)
		if !ok {
			return t
		}
		if _, own := a.Origin().Rhs().(*types.Struct); own && a.TypeArgs().Len() > 0 {
			return a
		}
		t = a.Rhs()
	}
}

type genericOwner interface {
	TypeParams() *types.TypeParamList
	TypeArgs() *types.TypeList
}

func (m *Mapper) collectSchemaFields(st *types.Struct, fields *[]Field, extends *[]Extend, extendsAt *[]int, fieldComments map[int]string) []Refinement {
	adapter := FieldAdapter[types.Type]{
		Fields: func(t types.Type) []EmbeddedField[types.Type] {
			st := t.Underlying().(*types.Struct)
			fields := make([]EmbeddedField[types.Type], st.NumFields())
			for i := range fields {
				f := st.Field(i)
				fields[i] = EmbeddedField[types.Type]{Type: f.Type(), Name: f.Name(), Tag: st.Tag(i), Exported: f.Exported(), Embedded: f.Embedded()}
			}
			return fields
		},
		Struct: func(t types.Type) (types.Type, bool, bool) {
			t = embeddedType(t)
			ptr, pointer := t.(*types.Pointer)
			if pointer {
				t = embeddedType(ptr.Elem())
			}
			_, ok := t.Underlying().(*types.Struct)
			return t, ok, pointer
		},
		Declared: func(t types.Type) bool {
			_, anonymous := types.Unalias(t).(*types.Struct)
			return !anonymous
		},
		Base: m.Tree,
		Lookup: func(t types.Type, name string) ([]int, bool) {
			obj, indexes, _ := types.LookupFieldOrMethod(t, false, structPackage(t), name)
			f, ok := obj.(*types.Var)
			return indexes, ok && f.IsField()
		},
		Describe: func(owner types.Type, index int) Field {
			return describeHiddenField(owner.Underlying().(*types.Struct).Field(index).Type())
		},
		Map: func(owner types.Type, index int, name string, omitted bool, tag TSTypeTag, hasTag bool) Field {
			inner := owner.Underlying().(*types.Struct)
			var comments map[int]string
			if inner == st {
				comments = fieldComments
			}
			field := inner.Field(index)
			f := m.collectField(field, inner.Tag(index), name, omitted, tag, hasTag, comments, index)
			// A promoted field belongs to its embedded type. Its tags
			// can use the parameters of that type, even in a generic outer
			// declaration with different parameters.
			if base, ok := owner.(genericOwner); ok && base.TypeArgs().Len() > 0 {
				origin := m.Tree(field.Origin().Type())
				if override, ok := f.Tree.(Opaque); ok {
					origin = Opaque{Source: override.Source, Actual: origin}
				}
				f.Tree = m.bindTypeArguments(f.Tree, origin, base.TypeParams(), base.TypeArgs())
			}
			return f
		},
	}
	mapped, bases, positions, refs := CollectJSONFields(types.Type(st), adapter, extends != nil)
	*fields = mapped
	if extends != nil {
		*extends = bases
	}
	if extendsAt != nil {
		*extendsAt = positions
	}
	return refs
}

func (m *Mapper) collectField(field *types.Var, tag, jsonName string, omitempty bool, tstag TSTypeTag, hasTSTag bool, fieldComments map[int]string, index int) Field {
	f := Field{Tree: m.Tree(field.Type()), Name: jsonName, GoName: field.Name(), Optional: omitempty || isPointer(field.Type())}
	f.JSONString = JSONStringOption(tag, f.Go().GoKind)
	if p, ok := field.Type().Underlying().(*types.Pointer); ok && f.JSONString {
		_, defined := types.Unalias(field.Type()).(*types.Named)
		f.JSONString = gojson.QuotesPointer(defined, isPointer(p.Elem()))
	}
	if f.JSONString {
		f.Tree = WithGo(Prim{Name: "string"}, f.Go())
	}
	ApplyValidation(&f, tag, m.validation)
	applyTSTypeTag(&f, tstag, hasTSTag)
	f.Comment = fieldComment(tag, fieldComments, index)
	f.ZodOmit = ParseZodOmitTag(tag)
	return f
}

func applyTSTypeTag(f *Field, tstag TSTypeTag, ok bool) {
	if !ok {
		return
	}
	if tstag.Type != "" {
		f.Tree = Opaque{Source: tstag.Type, Actual: f.Tree}
	}
	f.Readonly = tstag.Readonly
	if tstag.Required {
		f.Required = true
		f.Optional = false
	}
}

func fieldComment(tag string, comments map[int]string, index int) string {
	if comments != nil {
		if comment, ok := comments[index]; ok {
			if comment != "" {
				return comment
			}
		}
	}
	comment, _ := ParseTSDocTag(tag)
	return comment
}

// QuotePropName quotes a property name unless it is an ASCII JavaScript
// identifier. Whether a non-ASCII letter is one depends on the engine's
// Unicode version.
func QuotePropName(name string) string {
	if name == "" {
		return `""`
	}
	for i, r := range name {
		letter := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || r == '_' || r == '$'
		if !letter && (i == 0 || r < '0' || r > '9') {
			return ZodStringLiteral(name)
		}
	}
	return name
}

// ParseJSONTag returns the key encoding/json uses for a field with the struct
// tag rawTag, or "" for its Go name; whether omitempty or omitzero is set; and
// whether the decoder never sets the field.
func ParseJSONTag(rawTag string) (name string, omitempty bool, skip bool) {
	tag := reflect.StructTag(rawTag)
	jsonTag, ok := tag.Lookup("json")
	if !ok {
		return "", false, false
	}
	_, options, _ := strings.Cut(jsonTag, ",")
	for p := range strings.SplitSeq(options, ",") {
		if p == "omitempty" || p == "omitzero" {
			omitempty = true
		}
	}
	name, skip = gojson.FieldName(jsonTag)
	return name, omitempty, skip
}

func isPointer(t types.Type) bool {
	_, ok := t.Underlying().(*types.Pointer)
	return ok
}

// goKind returns the kind Zod schemas discriminate on for t behind any
// pointers: a well-known type such as time.Time, a basic kind, or a composite
// kind such as "slice".
func goKind(t types.Type) string {
	seen := make(map[types.Type]bool)
	// Resolve aliases at every pointer level; aliases of pointers have the
	// same validator semantics as the pointer they name.
	for {
		if alias, ok := t.(*types.Alias); ok {
			if kind := wellKnownGoKinds[TypeID(alias.Obj())]; kind != "" {
				return kind
			}
			t = types.Unalias(t)
		}
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			break
		}
		if seen[t] {
			return "unknown"
		}
		seen[t] = true
		t = ptr.Elem()
	}

	if named, ok := t.(*types.Named); ok {
		if obj := named.Obj(); obj.Pkg() != nil {
			fullPath := obj.Pkg().Path() + "." + obj.Name()
			if kind := wellKnownGoKinds[fullPath]; kind != "" {
				return kind
			}
		}
	}

	switch u := t.Underlying().(type) {
	case *types.Basic:
		if kind := basicKindNames[u.Kind()]; kind != "" {
			return kind
		}
		return "unknown"
	case *types.Slice:
		if basic, ok := types.Unalias(u.Elem()).Underlying().(*types.Basic); ok && basic.Kind() == types.Byte {
			return "[]byte"
		}
		return "slice"
	case *types.Array:
		return "array"
	case *types.Map:
		return "map"
	case *types.Struct:
		return "struct"
	case *types.Interface:
		return "interface"
	default:
		return "unknown"
	}
}

// ReflectValidatorKind returns the kind validator sees for t: the reflect
// kind behind any pointers, or "time.Time" for a struct convertible to it,
// which validator converts before comparing.
func ReflectValidatorKind(t reflect.Type) string {
	seen := make(map[reflect.Type]bool)
	for t.Kind() == reflect.Pointer {
		if seen[t] {
			return "unknown"
		}
		seen[t] = true
		t = t.Elem()
	}
	if t.Kind() == reflect.Struct && t.ConvertibleTo(reflect.TypeFor[time.Time]()) {
		return "time.Time"
	}
	return t.Kind().String()
}

// typesValidatorKind is ReflectValidatorKind for go/types.
func typesValidatorKind(t types.Type) string {
	seen := make(map[types.Type]bool)
	for {
		t = types.Unalias(t)
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			break
		}
		if seen[t] {
			return "unknown"
		}
		seen[t] = true
		t = ptr.Elem()
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if kind := basicKindNames[u.Kind()]; kind != "" {
			return kind // byte and rune are uint8 and int32.
		}
		if u.Kind() == types.UnsafePointer {
			return "unsafe.Pointer"
		}
		return u.Name()
	case *types.Array:
		return "array"
	case *types.Slice:
		return "slice"
	case *types.Map:
		return "map"
	case *types.Chan:
		return "chan"
	case *types.Signature:
		return "func"
	case *types.Interface:
		return "interface"
	case *types.Struct:
		// A struct convertible to time.Time has time's unexported fields,
		// whose package supplies time.Time without importing another copy.
		for i := range u.NumFields() {
			pkg := u.Field(i).Pkg()
			if pkg != nil && pkg.Path() == "time" {
				if obj := pkg.Scope().Lookup("Time"); obj != nil && types.ConvertibleTo(t, obj.Type()) {
					return "time.Time"
				}
			}
		}
		return "struct"
	}
	return "unknown"
}

// structPackage returns the package whose unexported fields a lookup on t may
// see. validator resolves cross-field targets by Go name, so an unexported
// field of the declaring package is a valid target.
func structPackage(t types.Type) *types.Package {
	if named, ok := types.Unalias(t).(*types.Named); ok {
		return named.Obj().Pkg()
	}
	if st, ok := t.Underlying().(*types.Struct); ok && st.NumFields() > 0 {
		return st.Field(0).Pkg()
	}
	return nil
}

// describeHiddenField records the kind metadata cross-field comparisons need
// for a field JSON never sets, without mapping its type to TypeScript.
func describeHiddenField(t types.Type) Field {
	f := Field{Tree: Prim{Go: &GoInfo{GoKind: goKind(t), IsPointer: isPointer(t), GoType: types.TypeString(t, func(p *types.Package) string { return p.Name() })}}}
	// Named arrays keep their length, as reflect.Kind reports Array for them.
	if array, ok := t.Underlying().(*types.Array); ok {
		n := array.Len()
		info := f.Go()
		info.ArrayLen = &n
		f.Tree = WithGo(f.Tree, info)
	}
	return f
}
