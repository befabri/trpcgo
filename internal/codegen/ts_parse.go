package codegen

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/befabri/trpcgo/internal/typemap"
)

// A TypeText is a type that a procedure or a definition holds as text, with
// the tree read from it.
type TypeText struct {
	// Holder names what holds the type, such as "User.email".
	Holder string
	Text   string
	Tree   typemap.Type
	// Tags are the types of the tstype tags that the text is or holds.
	Tags []string
	// declared holds the name of every definition and specialization.
	declared map[string]bool
}

// TypeTexts returns every type procs and defs hold as text, with the tree
// read from each.
func TypeTexts(procs []ProcEntry, defs []typemap.TypeDef) []TypeText {
	declared := make(map[string]bool)
	var declare func(typemap.TypeDef)
	declare = func(def typemap.TypeDef) {
		declared[def.Name] = true
		for _, specialization := range def.Specializations {
			declare(specialization)
		}
	}
	for _, def := range defs {
		declare(def)
	}
	var texts []TypeText
	add := func(holder, ts string, tree typemap.Type, tags []string) {
		if ts != "" {
			texts = append(texts, TypeText{Holder: holder, Text: ts, Tree: tree, Tags: tags, declared: declared})
		}
	}
	var definition func(string, typemap.TypeDef, typeParser)
	var element func(string, *typemap.ElementType, typeParser)
	field := func(holder string, f typemap.Field, p typeParser) {
		add(holder, f.Type, p.field(f), fieldTags(f))
		// ZodType ignores the field's own tag but not those of the anonymous
		// structs in its type.
		add(holder, f.ZodType, p.parse(f.ZodType), nestedTags(f))
		if f.Inline != nil {
			definition(holder, *f.Inline, p)
		}
		element(holder, f.Element, p)
		element(holder, f.Key, p)
	}
	element = func(holder string, e *typemap.ElementType, p typeParser) {
		for ; e != nil; e = e.Element {
			add(holder, e.Type, p.parse(e.Type), elementTags(e))
			if e.Inline != nil {
				definition(holder, *e.Inline, p)
			}
			element(holder, e.Key, p)
		}
	}
	definition = func(holder string, def typemap.TypeDef, p typeParser) {
		// An anonymous struct has no type parameters of its own and uses
		// those of the declaration around it.
		if len(def.TypeParams) > 0 {
			p = typeParser{params: def.TypeParams}
		}
		add(holder, def.AliasOf, p.parse(def.AliasOf), nil)
		add(holder, def.InstanceOf, p.parse(def.InstanceOf), nil)
		for _, base := range slices.Concat(def.Extends, def.ZodExtends) {
			add(holder, base, p.extend(base), nil)
		}
		for _, ts := range slices.Concat(def.UnionMembers, def.TypeParamBounds) {
			add(holder, ts, p.parse(ts), nil)
		}
		for instance, expansion := range def.Expansions {
			add(holder, instance, p.parse(instance), nil)
			add(holder, expansion, p.parse(expansion), nil)
		}
		for _, f := range def.Fields {
			field(holder+"."+f.Name, f, p)
		}
		if def.Underlying != nil {
			field(holder, *def.Underlying, p)
		}
		for _, specialization := range def.Specializations {
			definition(specialization.Name, specialization, p)
		}
	}
	for _, proc := range procs {
		for _, ts := range []string{proc.InputTS, proc.InputZod, proc.OutputTS, proc.OutputZod} {
			add(proc.Path, ts, typeParser{}.parse(ts), nil)
		}
	}
	for _, def := range defs {
		definition(def.Name, def, typeParser{})
	}
	return texts
}

// Check returns an error if the tree of t keeps as written any text but its
// tags, or refers to a name that nothing declares.
func (t TypeText) Check() error {
	var errs []error
	walk(t.Tree, func(node typemap.Type) {
		switch node := node.(type) {
		case typemap.Opaque:
			if !slices.Contains(t.Tags, node.Source) {
				errs = append(errs, fmt.Errorf("%s: %s is not read as a type the generator renders", t.Holder, node.Source))
			}
		case typemap.Ref:
			if !t.declared[node.ID] {
				errs = append(errs, fmt.Errorf("%s: %s refers to %s, which nothing declares", t.Holder, t.Text, node.ID))
			}
		}
	})
	return errors.Join(errs...)
}

// walk calls visit for tree and for every type in it.
func walk(tree typemap.Type, visit func(typemap.Type)) {
	visit(tree)
	switch tree := tree.(type) {
	case typemap.Ref:
		for _, arg := range tree.Args {
			walk(arg, visit)
		}
	case typemap.Array:
		walk(tree.Elem, visit)
	case typemap.Record:
		walk(tree.Key, visit)
		walk(tree.Value, visit)
	case typemap.Object:
		for _, f := range tree.Fields {
			walk(f.Tree, visit)
		}
	case typemap.Union:
		for _, member := range tree.Members {
			walk(member, visit)
		}
	case typemap.Extend:
		walk(tree.Base, visit)
	}
}

// fieldTags returns the types of the tstype tags that the type of f is or
// holds.
func fieldTags(f typemap.Field) []string {
	if f.TypeOverride {
		return []string{f.Type}
	}
	return nestedTags(f)
}

// nestedTags returns the types of the tstype tags of the anonymous structs in
// the type of f.
func nestedTags(f typemap.Field) []string {
	var tags []string
	if f.Inline != nil {
		for _, field := range f.Inline.Fields {
			tags = append(tags, fieldTags(field)...)
		}
	}
	return slices.Concat(tags, elementTags(f.Element), elementTags(f.Key))
}

// elementTags is nestedTags for the elements and keys of a collection.
func elementTags(e *typemap.ElementType) []string {
	var tags []string
	for ; e != nil; e = e.Element {
		if e.Inline != nil {
			for _, f := range e.Inline.Fields {
				tags = append(tags, fieldTags(f)...)
			}
		}
		tags = append(tags, elementTags(e.Key)...)
	}
	return tags
}

// A typeParser reads the text the generator renders types as, and keeps any
// other text as written.
type typeParser struct {
	// params are the type parameters of the declaration being read.
	params []string
}

// field returns the type of f. The type of a tstype tag is kept as written,
// and an anonymous struct is read from its fields, which may hold one.
func (p typeParser) field(f typemap.Field) typemap.Type {
	if f.TypeOverride {
		return typemap.Opaque{Source: f.Type}
	}
	if f.Inline != nil {
		fields := slices.Clone(f.Inline.Fields)
		for i := range fields {
			fields[i].Tree = p.field(fields[i])
		}
		// Reflection describes a recursive anonymous struct one level deeper
		// than it writes it, and the text is what is written.
		if object := (typemap.Object{Fields: fields}); (typemap.Printer{}).Print(object) == f.Type {
			return object
		}
	}
	return p.parse(f.Type)
}

// parse returns the tree ts is the text of.
func (p typeParser) parse(ts string) typemap.Type { return p.printed(p.read(ts), ts) }

// printed returns tree if it prints as ts, and otherwise ts kept as written.
func (p typeParser) printed(tree typemap.Type, ts string) typemap.Type {
	if (typemap.Printer{}).Print(tree) != ts {
		return typemap.Opaque{Source: ts}
	}
	return tree
}

// extend returns the tree of ts, a base an interface extends.
func (p typeParser) extend(ts string) typemap.Type {
	base, partial := ts, false
	if inner, ok := strings.CutPrefix(ts, "Partial<"); ok && strings.HasSuffix(inner, ">") {
		base, partial = inner[:len(inner)-1], true
	}
	return p.printed(typemap.Extend{Base: p.read(base), Partial: partial}, ts)
}

func (p typeParser) read(ts string) typemap.Type {
	opaque := typemap.Opaque{Source: ts}
	// all fails if a part is kept as written, since the printer cannot tell
	// whether it needs parentheses.
	all := func(parts []string) ([]typemap.Type, bool) {
		types := make([]typemap.Type, len(parts))
		for i, part := range parts {
			types[i] = p.read(strings.TrimSpace(part))
			if _, kept := types[i].(typemap.Opaque); kept {
				return nil, false
			}
		}
		return types, true
	}
	if parts := splitTopLevel(ts, '|'); len(parts) > 1 {
		if members, ok := all(parts); ok {
			return typemap.Union{Members: members}
		}
		return opaque
	}
	if elem, ok := strings.CutSuffix(ts, "[]"); ok {
		if inner, ok := strings.CutPrefix(elem, "("); ok && strings.HasSuffix(inner, ")") {
			elem = inner[:len(inner)-1]
		}
		if elems, ok := all([]string{elem}); ok {
			return typemap.Array{Elem: elems[0]}
		}
		return opaque
	}
	if fields, ok := inlineTypeFields(ts); ok {
		for i := range fields {
			fields[i].Tree = p.parse(fields[i].Type)
		}
		return typemap.Object{Fields: fields}
	}
	if inner, ok := strings.CutPrefix(ts, "Partial<"); ok && strings.HasSuffix(inner, ">") {
		if record, ok := p.read(inner[:len(inner)-1]).(typemap.Record); ok {
			record.Partial = true
			return record
		}
	}
	if name, list, ok := strings.Cut(ts, "<"); ok && identifier(name) && strings.HasSuffix(list, ">") {
		args, ok := all(splitTopLevel(list[:len(list)-1], ','))
		switch {
		case !ok:
			return opaque
		case name != "Record" || len(args) != 2:
			return typemap.Ref{ID: name, Args: args}
		case args[0] == typemap.Prim{Name: "string"} && args[1] == typemap.Prim{Name: "never"}:
			return typemap.Object{}
		}
		return typemap.Record{Key: args[0], Value: args[1]}
	}
	switch {
	case primitiveTypes[ts]:
		return typemap.Prim{Name: ts}
	case literal(ts):
		return typemap.Lit{Value: ts}
	case slices.Contains(p.params, ts):
		return typemap.Param{Name: ts}
	case identifier(ts):
		return typemap.Ref{ID: ts}
	}
	return opaque
}

var primitiveTypes = map[string]bool{
	"string": true, "number": true, "boolean": true, "bigint": true, "symbol": true, "object": true,
	"unknown": true, "any": true, "void": true, "null": true, "undefined": true, "never": true,
}

// literal reports whether ts is a string, a number or a boolean literal.
func literal(ts string) bool {
	if ts == "true" || ts == "false" {
		return true
	}
	if ts == "" {
		return false
	}
	if quote := ts[0]; quote == '"' || quote == '\'' {
		// The opening quote must close the literal at its last byte.
		for i := 1; i < len(ts); i++ {
			switch ts[i] {
			case '\\':
				i++
			case quote:
				return i == len(ts)-1
			}
		}
		return false
	}
	digits := strings.TrimPrefix(ts, "-")
	return digits != "" && strings.Trim(digits, "0123456789.eE+-") == "" && '0' <= digits[0] && digits[0] <= '9'
}

// identifier reports whether ts is one name.
func identifier(ts string) bool {
	for i, r := range ts {
		if r != '_' && r != '$' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return ts != ""
}
