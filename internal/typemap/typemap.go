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

	Underlying      Type      // Underlying basic type of a union.
	Specializations []TypeDef // Concrete generic schemas; TypeScript keeps the generic declaration.
	Alias           Type      // Right-hand side of a type alias.
	Bases           []Extend  // Embedded types that the interface extends.
	Instance        Type      // Fully applied generic type of a concrete schema.
	Bounds          []Type    // Constraints by parameter, nil where unconstrained.
	// Expansions holds the instances of a generic alias with what they stand
	// for, by [Ref.Instance], for those a tstype tag names as an argument:
	// the tag holds the reference alone.
	Expansions map[string]Ref

	// Written is what TypeScript has in place of the declaration, and Read
	// what a schema has, where methods of the Go type write or read the JSON.
	// Nil means that Go goes by the kind, which the rest of TypeDef describes.
	Written, Read Type
}

// Client returns d as TypeScript declares it: as what Go sends.
func (d TypeDef) Client() TypeDef { return d.standingFor(d.Written) }

// Schema returns d as a schema declares it: as what Go reads.
func (d TypeDef) Schema() TypeDef { return d.standingFor(d.Read) }

func (d TypeDef) standingFor(t Type) TypeDef {
	if t == nil {
		return d
	}
	return TypeDef{ID: d.ID, PkgPath: d.PkgPath, PkgName: d.PkgName, Name: d.Name, Comment: d.Comment, Kind: TypeDefAlias, Alias: t, Instance: d.Instance, Specializations: d.Specializations}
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

	// ZeroSkipped reports that the field comes from an embedded struct whose
	// validate tag skips the rules of its fields while the struct is zero.
	ZeroSkipped bool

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
	// tagParams holds, by the ID of a generic instance's schema or the
	// instance of a generic alias, the type parameters that tags in its type
	// arguments name, with the constraint of each; see shared.
	tagParams map[string]map[string]Type
	// tagChanges counts the changes to tagParams.
	tagChanges int
	// open holds the parameters that stand for any argument in a shared
	// instance, with what they are in TypeScript; see openParameter.
	open map[*types.TypeParam]Type

	// Types being described within the current definition. A type in progress
	// is not described again; see definitionScope.
	describing *typeutil.Map

	// withRules holds the answers of hasRules.
	withRules map[types.Type]bool

	// recursive holds the answers of recursivePointer.
	recursive map[*types.Named]bool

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
	progress []bool
}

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
	// A tag can name a parameter that no field uses. Map its argument
	// before the names are settled, and the arguments of the instances that
	// this finds.
	for mapped := -1; mapped != len(m.specializations); {
		mapped = len(m.specializations)
		for _, id := range slices.Sorted(maps.Keys(m.specializations)) {
			if args := m.specializations[id].args; args != nil {
				for arg := range args.Types() {
					m.Tree(arg)
				}
			}
		}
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
		tagParams:       make(map[string]map[string]Type),
		open:            make(map[*types.TypeParam]Type),
		describing:      new(typeutil.Map),
		withRules:       make(map[types.Type]bool),
		recursive:       make(map[*types.Named]bool),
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
	describing, tested, stops := m.describing, len(m.tested), m.stops
	m.describing = new(typeutil.Map)
	return func() {
		m.describing, m.tested, m.stops = describing, m.tested[:tested], stops
	}
}

// stopsAt reports whether t is in progress, which stops the mapping that asks.
// The trees being mapped depend on the answer.
func (m *Mapper) stopsAt(t types.Type) bool {
	m.tested = append(m.tested, t)
	if m.describing.At(t) == nil {
		return false
	}
	m.stops++
	return true
}

// memoized returns what mapType returns for t, from table where an earlier
// mapping of t holds.
func (m *Mapper) memoized(table map[types.Type][]mapped, t types.Type, mapType func() Type) Type {
hits:
	for _, hit := range table[t] {
		for i, tested := range hit.tested {
			if (m.describing.At(tested) != nil) != hit.progress[i] {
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
	entry := mapped{tree: tree, tested: tested, progress: make([]bool, len(tested))}
	for i, t := range tested {
		entry.progress[i] = m.describing.At(t) != nil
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
	display := m.displayNames()
	origins := make(map[string]TypeDef, len(m.defs))
	for id, d := range m.defs {
		origins[id] = ResolveTypeDef(d, display)
	}
	schemas, expansions := m.shared(origins, display)
	for _, schema := range schemas {
		origin := origins[schema.Instance.(Ref).ID]
		origin.Specializations = append(origin.Specializations, schema)
		origins[origin.ID] = origin
	}
	for instance, ref := range expansions {
		origin, declared := origins[ref.ID]
		if !declared {
			continue
		}
		if origin.Expansions == nil {
			origin.Expansions = make(map[string]Ref)
		}
		origin.Expansions[instance] = ref
		origins[ref.ID] = origin
	}
	byName := func(a, b TypeDef) int { return cmp.Compare(a.Name, b.Name) }
	for _, d := range origins {
		slices.SortFunc(d.Specializations, byName)
	}
	return slices.SortedFunc(maps.Values(origins), byName)
}

// Resolve assigns display names once all reachable types have been collected.
func (m *Mapper) Resolve(tree Type) Type { return ResolveType(tree, m.displayNames()) }

// shared returns what the references to one Go type share: the concrete
// schemas of the generic instances, with their tags bound, and the expansions
// of the alias instances that tags name.
//
// Every reference to one Go instance shares its schema. A struct written as
// a type argument can name the parameters of the declaration around it in
// its tags, which Go's type does not hold: Box[struct{ P any `tstype:"T"` }]
// is one instance wherever it is written, and T can be another type in each
// place, or a type of the package. The schema has the constraint of T there,
// or unknown. The
// client writes the struct in the declaration that holds it, where T keeps
// its meaning.
func (m *Mapper) shared(origins map[string]TypeDef, display map[string]string) (schemas map[string]TypeDef, expansions map[string]Ref) {
	schemas = make(map[string]TypeDef, len(m.specializations))
	for id, instance := range m.specializations {
		origin, declared := origins[instance.Instance.(Ref).ID]
		if !declared {
			continue
		}
		schema := ResolveTypeDef(instance.TypeDef, display)
		passed := func(shared, name string) {
			var bound Type
			if i := slices.Index(origin.TypeParams, name); i >= 0 && i < len(origin.Bounds) {
				bound = origin.Bounds[i]
			}
			m.passTag(shared, name, openBound(bound))
		}
		b := tagBinder{passed: passed, argument: func(name string) Type {
			if i := slices.Index(origin.TypeParams, name); i >= 0 && name != "_" && i < instance.args.Len() {
				return ResolveType(m.tagArgument(m.Tree(instance.args.At(i))), display)
			}
			return nil
		}}
		b.definition(&schema, origin)
		schemas[id] = schema
	}
	// Binding the schemas has named every instance that a tag expands.
	expansions = make(map[string]Ref, len(m.expansions))
	for instance, ref := range m.expansions {
		expansions[instance] = ResolveType(ref, display).(Ref)
	}
	// Each can pass its arguments on to others, which then leave the same
	// names open. Start again from the bound types until none is given more,
	// so that the result does not depend on the order.
	bound, named := maps.Clone(schemas), maps.Clone(expansions)
	for changes := -1; changes != m.tagChanges; {
		changes = m.tagChanges
		for id, names := range m.tagParams {
			names = maps.Clone(names)
			open := func(name string) Type { return names[name] }
			passed := func(shared, name string) { m.passTag(shared, name, names[name]) }
			if ref, ok := named[id]; ok {
				b := tagBinder{passed: passed, argument: open}
				expansions[id] = b.bind(ref, ref).(Ref)
			}
			if schema, ok := bound[id]; ok {
				b := tagBinder{passed: passed, supplied: open}
				b.definition(&schema, origins[schema.Instance.(Ref).ID])
				b = tagBinder{argument: open}
				schema.Instance = b.bind(schema.Instance, schema.Instance)
				schemas[id] = schema
			}
		}
	}
	return schemas, expansions
}

// passTag records that a tag in the type arguments of an instance names the
// type parameter name, whose arguments are all of type bound. shared is the ID
// of the instance's schema, or the instance of an alias.
func (m *Mapper) passTag(shared, name string, bound Type) {
	names := m.tagParams[shared]
	if names == nil {
		names = make(map[string]Type)
		m.tagParams[shared] = names
	}
	if known, ok := names[name]; ok {
		bound = joinBounds(known, bound)
		if Print(bound) == Print(known) {
			return
		}
	}
	names[name] = bound
	m.tagChanges++
}

// definition binds the tags of d, a concrete instance of origin that declares
// no type parameters. It has to run before either generator copies a field
// into another declaration, where a name can mean something else.
func (b *tagBinder) definition(d *TypeDef, origin TypeDef) {
	if d.Alias != nil {
		d.Alias = b.bind(d.Alias, origin.Alias)
		return
	}
	d.Fields = b.bind(Object{Fields: d.Fields}, Object{Fields: origin.Fields}).(Object).Fields
	d.Bases = slices.Clone(d.Bases)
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
	if alias, ok := t.(*types.Alias); ok {
		return m.aliasTree(alias, written)
	}
	if form := typesForm(t, false); !form.ByKind() {
		return m.ownShape(t, form, written)
	}
	return m.kindShape(t, written)
}

// kindShape is shape for a type that encoding/json writes and reads by its
// kind.
func (m *Mapper) kindShape(t types.Type, written bool) Type {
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
		if bound, open := m.open[t]; open {
			return bound
		}
		return Param{Name: typeScriptIdentifier(t.Obj().Name())}
	case *types.Pointer:
		return m.target(t.Elem(), written)
	case *types.Slice:
		if typesIsBytes(t) {
			return Prim{Name: "string"}
		}
		return Array{Elem: m.elementTree(t.Elem(), written)}
	case *types.Array:
		return Array{Elem: child(t.Elem())}
	case *types.Map:
		record := Record{Key: m.keyTree(t.Key(), written), Value: child(t.Elem())}
		if named, ok := types.Unalias(t.Key()).(*types.Named); ok && len(m.metas[TypeID(named.Obj())].ConstValues) > 0 && typesKeyForm(named).ByKind() && typesForm(named, false).ByKind() {
			record.Partial = true // The declaration of the key lists its constants.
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
	m.resolved = nil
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
func (m *Mapper) bindTypeArguments(t, origin Type, params *types.TypeParamList, args *types.TypeList, body types.Type) Type {
	if args.Len() == 0 {
		return t
	}
	index := func(name string) int {
		for i := range params.Len() {
			if name != "_" && typeScriptIdentifier(params.At(i).Obj().Name()) == name {
				return i
			}
		}
		return -1
	}
	b := tagBinder{
		argument: func(name string) Type {
			if i := index(name); i >= 0 {
				return m.tagArgument(m.Tree(args.At(i)))
			}
			return nil
		},
		passed: func(shared, name string) { m.passTag(shared, name, parameterBound(params, index(name), body)) },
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
	if ptr, ok := underlying.(*types.Pointer); ok && !m.recursivePointer(t) {
		// A defined pointer is written out as its target.
		if pointsNowhere(t) {
			return Prim{Name: "unknown"}
		}
		return m.definedPointer(t, ptr, written)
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
	case *types.Map, *types.Slice, *types.Array, *types.Pointer:
		m.registerAlias(id, name, underlying, m.metas[id], obj)
		return m.ref(id, name)
	}
	return m.shape(underlying, written)
}

// recursivePointer reports whether the defined pointer t leads back to itself
// through types that have no declaration, such as a field of type P in
// type P *struct{ Next P }. Writing it out would never end, so it is declared.
func (m *Mapper) recursivePointer(t *types.Named) bool {
	t = t.Origin()
	recursive, known := m.recursive[t]
	if !known {
		recursive = !pointsNowhere(t) && leadsTo(t.Underlying(), t, new(typeutil.Map))
		m.recursive[t] = recursive
	}
	return recursive
}

// pointsNowhere reports whether t is a pointer that leads to pointers alone,
// such as type P *P.
func pointsNowhere(t types.Type) bool {
	var seen typeutil.Map
	for {
		ptr, ok := t.Underlying().(*types.Pointer)
		if !ok {
			return false
		}
		if seen.Set(t, true) != nil {
			return true
		}
		t = ptr.Elem()
	}
}

// leadsTo reports whether writing t out reaches an instance of target. A
// type with a declaration is not written out, but its type arguments are.
func leadsTo(t types.Type, target *types.Named, seen *typeutil.Map) bool {
	if alias, ok := t.(*types.Alias); ok {
		for arg := range alias.TypeArgs().Types() {
			if leadsTo(arg, target, seen) {
				return true
			}
		}
		t = types.Unalias(t)
	}
	if seen.Set(t, true) != nil {
		return false
	}
	switch t := t.(type) {
	case *types.Named:
		if t.Origin() == target {
			return true
		}
		if ptr, ok := t.Underlying().(*types.Pointer); ok && leadsTo(ptr.Elem(), target, seen) {
			return true
		}
		for arg := range t.TypeArgs().Types() {
			if leadsTo(arg, target, seen) {
				return true
			}
		}
	case *types.Pointer:
		return leadsTo(t.Elem(), target, seen)
	case *types.Slice:
		return leadsTo(t.Elem(), target, seen)
	case *types.Array:
		return leadsTo(t.Elem(), target, seen)
	case *types.Map:
		return leadsTo(t.Key(), target, seen) || leadsTo(t.Elem(), target, seen)
	case *types.Struct:
		for _, field := range FieldTypes(types.Type(t), structFields()) {
			if leadsTo(field, target, seen) {
				return true
			}
		}
	}
	return false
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
		rhs := expandedFrom(m.bindTypeArguments(m.Tree(t.Rhs()), declared, origin.TypeParams(), t.TypeArgs(), genericBody(t)), declared)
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

	st := named.Underlying().(*types.Struct)
	params, bounds := declarationTypeParams(named.Obj(), st)
	meta := m.metas[id]
	def := TypeDef{
		ID:         id,
		PkgPath:    pkgPath(named.Obj()),
		PkgName:    pkgName(named.Obj()),
		Name:       name,
		Kind:       TypeDefInterface,
		Comment:    meta.Comment,
		TypeParams: params,
		Bounds:     bounds,
	}
	def.Refinements = m.collectSchemaFields(st, &def.Fields, &def.Bases, &def.ExtendsAt, meta.FieldComments)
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
		Underlying:   m.Tree(underlying),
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
	alias := m.body(underlying)
	m.defs[id] = TypeDef{ID: id, PkgPath: pkgPath(obj), PkgName: pkgName(obj), Name: name, Kind: TypeDefAlias, Alias: alias,
		Comment:    meta.Comment,
		TypeParams: params,
		Bounds:     bounds,
	}
}

// definedPointer returns what the defined pointer t points to, written out.
func (m *Mapper) definedPointer(t *types.Named, ptr *types.Pointer, written bool) Type {
	target := m.target(ptr.Elem(), written)
	if t.TypeArgs().Len() == 0 {
		return expandedFrom(target, nil)
	}
	// The tags of the target are those of the generic declaration, as they
	// are behind a generic alias.
	origin := m.shape(t.Origin().Underlying(), false)
	return expandedFrom(m.bindTypeArguments(target, origin, t.Origin().TypeParams(), t.TypeArgs(), genericBody(t)), origin)
}

// body returns what the declaration of a collection or a defined pointer over
// underlying says.
func (m *Mapper) body(underlying types.Type) Type {
	ptr, ok := underlying.(*types.Pointer)
	if !ok {
		return m.Tree(underlying)
	}
	// An instance of another declared pointer.
	if named, ok := types.Unalias(ptr.Elem()).(*types.Named); ok && named.TypeArgs().Len() > 0 {
		if inner, ok := named.Underlying().(*types.Pointer); ok {
			body := writtenOut(m.definedPointer(named, inner, false))
			return WithGo(body, m.goInfo(ptr, body))
		}
	}
	return writtenOut(m.Tree(ptr))
}

// writtenOut returns t, what a declared pointer stands for, without a
// reference to an instance of another alias at its root. TypeScript resolves
// the arguments of an alias at once, so type P = List<P> is circular, and
// type P = P[] is not.
func writtenOut(t Type) Type {
	ref, ok := t.(Ref)
	if !ok {
		return t
	}
	if zod, ok := ref.Zod.(Ref); ref.Alias && ref.Zod != nil || ok && zod.Zod != nil {
		// What an alias stands for, or the instance it names.
		if body := writtenOut(ref.Zod); ref.Alias || !sameReference(body, ref.Zod) {
			return WithGo(body, Info(ref))
		}
		return t
	}
	if info := Info(ref); len(ref.Args) > 0 && info.Element != nil {
		switch info.GoKind {
		case "slice", "array":
			return WithGo(Array{Elem: info.Element}, info)
		case "map":
			return WithGo(Record{Key: info.Key, Value: info.Element, Partial: len(Info(info.Key).EnumValues) > 0}, info)
		}
	}
	return t
}

func sameReference(a, b Type) bool {
	x, ok := a.(Ref)
	y, also := b.(Ref)
	return ok && also && x.ID == y.ID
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

// structFields reads the fields of a struct for [CollectJSONFields].
func structFields() FieldAdapter[types.Type] {
	return FieldAdapter[types.Type]{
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
	}
}

type genericOwner interface {
	TypeParams() *types.TypeParamList
	TypeArgs() *types.TypeList
}

// genericBody returns what the generic declaration of t, an instance, declares.
func genericBody(t types.Type) types.Type {
	switch t := t.(type) {
	case *types.Named:
		return t.Origin().Underlying()
	case *types.Alias:
		return t.Origin().Rhs()
	}
	return t
}

func (m *Mapper) collectSchemaFields(st *types.Struct, fields *[]Field, extends *[]Extend, extendsAt *[]int, fieldComments map[int]string) []Refinement {
	adapter := structFields()
	adapter.Declared = func(t types.Type) bool {
		_, anonymous := types.Unalias(t).(*types.Struct)
		// What embeds a type with methods and does not get them goes by its
		// fields, which the declaration of the type does not show.
		return !anonymous && typesForm(t, false).ByKind()
	}
	adapter.Base = m.Tree
	adapter.Rules = m.validation.TagRules
	adapter.Lookup = func(t types.Type, name string) ([]int, bool) {
		obj, indexes, _ := types.LookupFieldOrMethod(t, false, structPackage(t), name)
		f, ok := obj.(*types.Var)
		return indexes, ok && f.IsField()
	}
	adapter.Describe = func(owner types.Type, index int) Field {
		return describeHiddenField(owner.Underlying().(*types.Struct).Field(index).Type())
	}
	adapter.Map = func(owner types.Type, index int, name string, omitted bool, tag TSTypeTag, hasTag bool) Field {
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
			f.Tree = expandedFrom(m.bindTypeArguments(f.Tree, origin, base.TypeParams(), base.TypeArgs(), genericBody(owner)), origin)
		} else if inner != st {
			f.Tree = expandedFrom(f.Tree, nil)
		}
		return f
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
	ApplyTSTypeTag(&f, tstag, hasTSTag)
	f.Comment = fieldComment(tag, fieldComments, index)
	f.ZodOmit = ParseZodOmitTag(tag)
	return f
}

// ApplyTSTypeTag applies a parsed tstype tag to f; ok reports whether the
// field has one.
func ApplyTSTypeTag(f *Field, tstag TSTypeTag, ok bool) {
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
	form := typesForm(t, false)
	if form.Kind != "" {
		return form.Kind
	}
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

	if named, ok := t.(*types.Named); ok && form.ByKind() {
		if kind := wellKnownGoKinds[TypeID(named.Obj())]; kind != "" {
			return kind
		}
	}
	return basicKind(t)
}

// basicKind returns the kind of a type that is no pointer, whatever its
// methods are.
func basicKind(t types.Type) string {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if kind := basicKindNames[u.Kind()]; kind != "" {
			return kind
		}
		return "unknown"
	case *types.Slice:
		if typesIsBytes(u) {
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
