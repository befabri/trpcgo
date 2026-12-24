package codegen

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
	"github.com/befabri/trpcgo/zodconfig"
)

// Concrete references already identify their schemas. Specializations
// carry bound tags and declare no type parameters of their own.
func schemaDefinitions(defs []typemap.TypeDef) []typemap.TypeDef {
	out := make([]typemap.TypeDef, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Schema())
	}
	for _, def := range defs {
		for _, instance := range def.Specializations {
			out = append(out, instance.Schema())
		}
	}
	return out
}

// expandZodInheritance flattens each definition's Extends into its own fields
// and refinements. Zod's extend, merge, and partial cannot be applied to a
// refined object, so inheritance cannot be expressed as schema composition.
func expandZodInheritance(defs map[string]typemap.TypeDef, reachable map[string]bool) (map[string]typemap.TypeDef, error) {
	expanded := make(map[string]typemap.TypeDef, len(defs))
	visiting := make(map[string]bool)
	var expand func(string) (typemap.TypeDef, error)
	expand = func(name string) (typemap.TypeDef, error) {
		if def, ok := expanded[name]; ok {
			return def, nil
		}
		def, ok := defs[name]
		if !ok {
			return typemap.TypeDef{}, fmt.Errorf("zod inheritance base %q is not defined", name)
		}
		if visiting[name] {
			return typemap.TypeDef{}, fmt.Errorf("cyclic Zod inheritance at %q", name)
		}
		visiting[name] = true
		defer delete(visiting, name)
		type inherited struct {
			at     int
			fields []typemap.Field
		}
		var bases []inherited
		var refs []typemap.Refinement
		for i, ext := range def.Bases {
			baseName, partial := schemaName(ext.Base), ext.Partial
			if base, ok := defs[baseName]; !ok || base.Kind != typemap.TypeDefInterface {
				// A base mapped to a scalar such as time.Time has no object
				// shape, so the type degrades to unknown.
				def.Kind, def.Alias = typemap.TypeDefAlias, typemap.Prim{Name: "unknown"}
				def.Fields, def.Refinements, def.Bases = nil, nil, nil
				expanded[name] = def
				return def, nil
			}
			base, err := expand(baseName)
			if err != nil {
				return typemap.TypeDef{}, err
			}
			baseFields := slices.Clone(base.Fields)
			baseRefs := slices.Clone(base.Refinements)
			if partial {
				var presence []string
				for i := range baseFields {
					baseFields[i].Optional = true
					// Omitted validation does not prevent a supplied field from
					// allocating the embedded Go pointer.
					presence = append(presence, baseFields[i].Name)
				}
				for i := range baseFields {
					if len(baseFields[i].WhenAnyPresent) == 0 {
						baseFields[i].WhenAnyPresent = presence
					}
				}
				for i := range baseRefs {
					if len(baseRefs[i].WhenAnyPresent) == 0 {
						baseRefs[i].WhenAnyPresent = presence
					}
				}
			}
			at := 0
			if i < len(def.ExtendsAt) {
				at = def.ExtendsAt[i]
			}
			bases = append(bases, inherited{at: at, fields: baseFields})
			refs = append(refs, baseRefs...)
		}
		// Inherited fields take the place of their embedded Go field, so the
		// flattened list follows encoding/json's byIndex order. That order
		// decides which field a case-insensitive key match selects.
		slices.SortStableFunc(bases, func(a, b inherited) int { return cmp.Compare(a.at, b.at) })
		var fields []typemap.Field
		next := 0
		for _, base := range bases {
			for next < base.at && next < len(def.Fields) {
				fields = append(fields, def.Fields[next])
				next++
			}
			fields = append(fields, base.fields...)
		}
		def.Fields = append(fields, def.Fields[next:]...)
		def.Refinements = append(refs, def.Refinements...)
		def.Bases = nil
		expanded[name] = def
		return def, nil
	}
	for _, name := range slices.Sorted(maps.Keys(reachable)) {
		if _, ok := defs[name]; !ok {
			continue
		}
		if _, err := expand(name); err != nil {
			return nil, err
		}
	}
	return expanded, nil
}

// zodDives gives a reference that closes a recursion the element and key its
// dive rules reach.
//
// The mapper stops a recursive collection at its own name: the reference
// holds no children, and the declaration does. A rule after dive applies to
// those children, so the field's schema writes the collection out from them,
// one level for each dive. Every consumer of a field reads them from its
// type, where this pass puts them once, so the checks, the dependencies, the
// shapes and the schema agree on what a dive reaches.
//
// The element of a collection of anonymous structs holds the field that
// dives back into the collection, so written out it would hold itself. A
// struct in a restored element is therefore named: a declared alias by its
// own schema, an anonymous struct by a schema declared for the purpose.
type zodDives struct {
	defs map[string]typemap.TypeDef
	// probe writes two schemas for the same value to compare them.
	probe zodSchemaEmitter
	// declared lists the element schemas declared so far, by name.
	declared []string
}

// zodElementPrefix names the schema of the anonymous struct a recursive
// collection holds.
const zodElementPrefix = "$goElement$"

// resolveZodDives returns the reachable definitions with the children their
// dive rules reach, and the element schemas those rules name.
func resolveZodDives(defs map[string]typemap.TypeDef, reachable map[string]bool, style typemap.ZodStyle, allowUnknownFields bool) map[string]typemap.TypeDef {
	d := zodDives{defs: maps.Clone(defs), probe: zodSchemaEmitter{style: style, allowUnknownFields: allowUnknownFields, checks: newZodSchemaChecks(), zeros: new(zodZeroChecks)}}
	resolved := maps.Clone(defs)
	names := slices.Sorted(maps.Keys(reachable))
	for len(names) > 0 {
		for _, name := range names {
			if def, ok := d.defs[name]; ok {
				resolved[name] = d.definition(def)
			}
		}
		// An element schema holds fields with dive rules of their own.
		names, d.declared = d.declared, nil
	}
	return resolved
}

func (d *zodDives) definition(def typemap.TypeDef) typemap.TypeDef {
	def.Fields, _ = d.fields(def.Fields)
	// The exported schema of a collection validates every struct its elements
	// reach.
	def.Alias, _ = d.resolve(def.Alias, zodRootScope(typemap.Info(def.Alias).Element))
	return def
}

// fields resolves the types of the fields a schema holds. A field that no
// rule reaches is resolved as well: its tag is checked all the same.
func (d *zodDives) fields(fields []typemap.Field) ([]typemap.Field, bool) {
	changed := false
	for i, f := range fields {
		if f.ZodOmit {
			continue
		}
		scope, err := typemap.FieldValidationScope(f)
		if err != nil {
			continue
		}
		tree, ok := d.resolve(f.Tree, scope)
		if !ok {
			continue
		}
		if !changed {
			fields, changed = slices.Clone(fields), true
		}
		fields[i].Tree = tree
		fields[i].InvalidZod = typemap.InvalidZodScopeRules(scope, tree)
	}
	return fields, changed
}

// resolve returns t with the children the rules of scope reach, and whether
// that differs from t.
func (d *zodDives) resolve(t typemap.Type, scope typemap.ValidationScope) (typemap.Type, bool) {
	if t == nil {
		return nil, false
	}
	info := typemap.Info(t)
	children := typemap.GoInfo{Element: info.Element, Key: info.Key, Inline: info.Inline}
	changed := false
	if info.Inline != nil {
		if fields, ok := d.fields(info.Inline.Fields); ok {
			inline := *info.Inline
			inline.Fields = fields
			children.Inline, changed = &inline, true
		}
	}
	if scope.Element != nil || scope.Keys != nil {
		_, named := schemaFieldType(t).(typemap.Ref)
		if named && children.Element == nil && (info.GoKind == "slice" || info.GoKind == "array" || info.GoKind == "map") {
			if element, key, ok := d.children(t); ok && !d.declaresDive(element, scope) {
				children.Element, children.Key, changed = element, key, true
			}
		}
	}
	var below typemap.ValidationScope
	if scope.Element != nil {
		below = *scope.Element
	}
	if element, ok := d.resolve(children.Element, below); ok {
		children.Element, changed = element, true
	}
	if !changed {
		return t, false
	}
	return typemap.WithChildren(t, children), true
}

// children returns the element and key of the collection t names, from its
// declaration. Nothing declares a reference written by hand.
func (d *zodDives) children(t typemap.Type) (element, key typemap.Type, ok bool) {
	seen := make(map[string]bool)
	for {
		name := schemaName(t)
		def, declared := d.defs[name]
		if !declared || seen[name] || def.Kind != typemap.TypeDefAlias {
			return nil, nil, false
		}
		seen[name] = true
		t = def.Alias
		if info := typemap.Info(t); info.Element != nil {
			return d.element(name, info.Element), info.Key, true
		}
		// An alias of another collection.
	}
}

// element returns t, an element of the collection owner as its declaration
// holds it, for a dive to write out: with every struct named, and with a
// collection it holds closed again, so that a further dive takes that
// collection's own children.
func (d *zodDives) element(owner string, t typemap.Type) typemap.Type {
	switch n := t.(type) {
	case typemap.Array:
		n.Elem = d.element(owner, n.Elem)
		return n
	case typemap.Record:
		n.Value = d.element(owner, n.Value)
		return n
	case typemap.Ref:
		// An alias of a collection without a name is written out as well.
		switch typemap.Schema(n).(type) {
		case typemap.Array, typemap.Record:
			n.Zod = d.element(owner, n.Zod)
			return n
		}
	}
	info := typemap.Info(t)
	switch n := schemaFieldType(t).(type) {
	case typemap.Object:
		if def, declared := d.defs[schemaName(t)]; declared && def.Kind == typemap.TypeDefAlias {
			return typemap.WithChildren(t, typemap.GoInfo{})
		}
		name := zodElementPrefix + owner
		if _, declared := d.defs[name]; !declared {
			d.defs[name] = typemap.TypeDef{ID: name, Name: name, Kind: typemap.TypeDefInterface, Fields: n.Fields, Refinements: n.Refinements}
			d.declared = append(d.declared, name)
		}
		info.Element, info.Key, info.Inline = nil, nil, nil
		return typemap.WithGo(typemap.Ref{ID: name}, info)
	case typemap.Ref:
		if info.Element != nil || info.Key != nil {
			return typemap.WithChildren(t, typemap.GoInfo{})
		}
	}
	return t
}

// declaresDive reports whether a dive with the rules of scope validates
// what the schema of the collection itself validates: it enters the structs
// the collection holds and adds no rule to them. The field then names that
// schema, with its own rules on the collection.
func (d *zodDives) declaresDive(element typemap.Type, scope typemap.ValidationScope) bool {
	if scope.Keys != nil || scope.Element == nil || scope.Element.Element != nil || scope.Element.Keys != nil {
		return false
	}
	if typemap.Info(element).GoKind != "struct" {
		return false
	}
	field := typemap.Field{Tree: element}
	for _, context := range []bool{false, true} {
		probe := d.probe
		probe.arrayContext = context
		if probe.scopedFieldToZod(field, *scope.Element) != probe.scopedFieldToZod(field, typemap.ValidationScope{}) {
			return false
		}
	}
	return true
}

// validateZodScopes runs before writing the module, so malformed structural
// rules produce a field-specific generation error and never a partial schema.
func validateZodScopes(order []string, defs map[string]typemap.TypeDef, strict bool) error {
	var checkField func(typemap.Field, typemap.ValidationScope, string) error
	checkDefinition := func(def typemap.TypeDef, path string) error {
		fields := make(map[string]typemap.Field, len(def.Fields))
		for _, field := range def.Fields {
			if field.Name == "__proto__" {
				// Zod neither checks nor outputs this key, so the schema
				// would accept every value the server rejects.
				return fmt.Errorf("zod validation %s.%s: Zod skips an object key named __proto__; give the field another JSON name", path, field.Name)
			}
			if field.ZodOmit {
				continue
			}
			scope, err := typemap.FieldValidationScope(field)
			if err != nil {
				return fmt.Errorf("zod validation %s.%s: %w", path, field.Name, err)
			}
			if err := checkField(field, scope, path+"."+field.Name); err != nil {
				return err
			}
			fields[field.Name] = field
		}
		for _, ref := range def.Refinements {
			if rule, ok := zodComparedByMethod(ref, fields); ok && strict {
				return fmt.Errorf("zod validation %s.%s: rule %q compares a value that only a method of its Go type reads", path, ref.Field, typemap.ValidateRuleText(rule))
			}
		}
		if def.Kind == typemap.TypeDefInterface {
			return nil
		}
		return checkField(declaredField(def), typemap.ValidationScope{}, path)
	}
	checkField = func(field typemap.Field, scope typemap.ValidationScope, path string) error {
		if field.ValidationError != "" {
			return fmt.Errorf("zod validation %s: %s", path, field.ValidationError)
		}
		if scope.Element != nil && field.Tree == nil {
			return fmt.Errorf("zod validation %s: dive requires concrete Go type metadata", path)
		}
		field.Validate = scope.Rules
		if err := validateZodConfiguredRules(field, strict); err != nil {
			return fmt.Errorf("zod validation %s: %w", path, err)
		}
		if err := typemap.ValidateZodFieldRules(field); err != nil {
			return fmt.Errorf("zod validation %s: %w", path, err)
		}
		if err := validateZodArrayRules(field); err != nil {
			return fmt.Errorf("zod validation %s: %w", path, err)
		}
		if err := validateZodReferencePaths(scope.Rules); err != nil {
			return fmt.Errorf("zod validation %s: %w", path, err)
		}
		t := schemaContainer(field, scope)
		_, isArray := t.(typemap.Array)
		_, record := t.(typemap.Record)
		info := field.Go()
		kind := info.GoKind
		if record {
			kind = "map"
			key := typemap.Info(info.Key)
			if key.IsPointer || !zodKeyKind(key.GoKind) {
				return fmt.Errorf("zod validation %s{key}: encoding/json does not read a map key of kind %s; use a string, an integer or a type with UnmarshalText", path, key.GoKind)
			}
		} else if isArray && kind == "" {
			kind = "slice"
		}
		if scope.Keys != nil && kind != "map" {
			return fmt.Errorf("zod validation %s: keys/endkeys requires a map, got %s", path, typemap.PrintZod(field.Tree))
		}
		if scope.Element != nil && kind != "map" && kind != "slice" && kind != "array" && kind != "[]byte" {
			got := typemap.Printer{Zod: true, Name: func(r typemap.Ref) string { return strings.TrimPrefix(r.DisplayName(), zodElementPrefix) }}
			return fmt.Errorf("zod validation %s: dive requires an array, slice or map, got %s", path, got.Print(typemap.Validated(field.Tree)))
		}
		if ref, ok := t.(typemap.Ref); ok && len(ref.Args) > 0 {
			return fmt.Errorf("zod validation %s: generic type %s requires concrete Go type metadata", path, typemap.PrintZod(field.Tree))
		}
		if info.Inline != nil {
			if err := checkDefinition(*info.Inline, path); err != nil {
				return err
			}
		}
		if scope.Keys != nil || info.Key != nil {
			if info.Key == nil {
				return fmt.Errorf("zod validation %s{key}: keys requires concrete Go key metadata", path)
			}
			var keyScope typemap.ValidationScope
			if scope.Keys != nil {
				keyScope = *scope.Keys
			}
			if err := checkField(typemap.Field{Tree: info.Key}, keyScope, path+"{key}"); err != nil {
				return err
			}
		}
		if scope.Element != nil || info.Element != nil {
			var child typemap.ValidationScope
			if scope.Element != nil {
				child = *scope.Element
			}
			element := info.DiveElement()
			if element == nil {
				// A reference that closes a cycle keeps no element when the
				// dive validates what its declaration's schema does, which
				// the field then names. When nothing declares it, a further
				// rule has no element to apply to.
				if _, declared := defs[schemaName(field.Tree)]; !declared && (len(child.Rules) > 0 || child.Element != nil) {
					return fmt.Errorf("zod validation %s[]: dive requires concrete Go element metadata", path)
				}
				return nil
			}
			return checkField(typemap.Field{Tree: element}, child, path+"[]")
		}
		return nil
	}
	for _, name := range order {
		if err := checkDefinition(defs[name], name); err != nil {
			return err
		}
	}
	return nil
}

// zodKeyKind reports whether encoding/json reads an object key into a map key
// of kind.
func zodKeyKind(kind string) bool {
	switch kind {
	case "", "string", "time.Time", typemap.KindText:
		return true
	}
	return zodIntegerKind(kind)
}

func validateZodReferencePaths(rules []typemap.ValidateRule) error {
	for _, rule := range rules {
		if rule.Tag == "" && len(rule.Alternatives) == 0 {
			return fmt.Errorf("empty validation rule")
		}
		if _, crossField := typemap.CrossFieldOp(rule.Tag); crossField && strings.ContainsAny(rule.Param, ".[") {
			return fmt.Errorf("%s=%s: nested field references are not supported", rule.Tag, rule.Param)
		}
		if err := validateZodReferencePaths(rule.Alternatives); err != nil {
			return err
		}
	}
	return nil
}

func validateZodConfiguredRules(f typemap.Field, strict bool) error {
	info := f.Go()
	var check func([]typemap.ValidateRule) error
	check = func(rules []typemap.ValidateRule) error {
		for _, rule := range rules {
			if len(rule.Alternatives) > 0 {
				if err := check(rule.Alternatives); err != nil {
					return err
				}
				continue
			}
			if rule.Custom != nil && rule.Custom.ServerOnly {
				continue
			}
			if rule.Custom == nil && !typemap.ValidatorAcceptsKind(rule.Tag, cmp.Or(info.ValidatorKind, info.GoKind)) {
				return fmt.Errorf("rule %q panics in validator on Go kind %s", rule.Tag, cmp.Or(info.ValidatorKind, info.GoKind))
			}
			if strict && len(typemap.UnsupportedZodRules([]typemap.ValidateRule{rule})) > 0 {
				return fmt.Errorf("rule %q has no client counterpart; configure a predicate or mark it serverOnly", rule.Tag)
			}
			if (strict || rule.Custom != nil) && len(typemap.InvalidZodRules([]typemap.ValidateRule{rule}, info)) > 0 {
				return fmt.Errorf("rule %q with parameter %q cannot validate Go kind %s", rule.Tag, rule.Param, info.GoKind)
			}
		}
		return nil
	}
	return check(f.Validate)
}

// resolveZodStructRules maps each configured struct rule to the one reachable
// struct its key names. A key matching no struct or several fails, so a
// misspelled or ambiguous type never silently drops a rule.
func resolveZodStructRules(config zodconfig.Config, defs map[string]typemap.TypeDef, reachable map[string]bool) (map[string][]zodconfig.StructRule, error) {
	result := make(map[string][]zodconfig.StructRule)
	for _, key := range slices.Sorted(maps.Keys(config.StructRules)) {
		matches := typesNamed(key, defs)
		if len(matches) > 1 { // Only an input has a schema for the rule.
			matches = slices.DeleteFunc(matches, func(name string) bool { return !reachable[name] })
		}
		switch last := len(matches) - 1; {
		case last < 0:
			return nil, fmt.Errorf("struct validation %q must identify one generated Go type (matched none)", key)
		case last > 0: // The first can have the Go name of all.
			return nil, fmt.Errorf("struct validation %q must identify one generated Go type (matched %s): write %s for that one, or give the types different names in Go", key, strings.Join(matches, " and "), matches[last])
		}
		name := matches[0]
		if defs[name].Kind != typemap.TypeDefInterface {
			return nil, fmt.Errorf("struct validation %q refers to a non-struct type", key)
		}
		if !reachable[name] {
			return nil, fmt.Errorf("struct validation %q refers to %s, which is not a procedure input type or reachable from one", key, name)
		}
		result[name] = append(result[name], config.StructRules[key]...)
	}
	for _, alias := range slices.Sorted(maps.Keys(config.Imports)) {
		if strings.HasSuffix(alias, "Schema") && reachable[strings.TrimSuffix(alias, "Schema")] {
			return nil, fmt.Errorf("validation import %q conflicts with a generated schema", alias)
		}
	}
	return result, nil
}

// ruledStructs returns the IDs of the types in defs that the struct rules of
// program name.
func ruledStructs(program *typemap.ValidationProgram, defs []typemap.TypeDef) map[string]bool {
	if program == nil || len(program.Config.StructRules) == 0 {
		return nil
	}
	byName := make(map[string]typemap.TypeDef, len(defs))
	for _, def := range schemaDefinitions(defs) {
		byName[def.Name] = def
	}
	ruled := make(map[string]bool)
	for key, rules := range program.Config.StructRules {
		for _, name := range typesNamed(key, byName) {
			if len(rules) > 0 {
				ruled[byName[name].ID] = true
			}
		}
	}
	return ruled
}

// typesNamed returns the names of the types that key can mean: the generated
// name of one, or the Go name with the path of the package. As in Go, a type of
// the package hides those that its functions declare. Several of those can have
// one Go name, which is also the generated name of the first.
func typesNamed(key string, defs map[string]typemap.TypeDef) []string {
	if def, generated := defs[key]; generated {
		if def.GoName != def.PkgPath+"."+key {
			return []string{key}
		}
		key = def.GoName
	}
	var names []string
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		switch def := defs[name]; key {
		case def.ID:
			return []string{name}
		case def.GoName, def.PkgPath + "." + def.Name:
			names = append(names, name)
		}
	}
	return names
}

// hoistZodCustomPredicates moves each configured predicate into a
// module-scope factory, so a generated callback's locals, such as value, data,
// check or result, never shadow an identifier the predicate uses. A factory
// evaluates its expression when called, inside the caller's error handling.
func hoistZodCustomPredicates(order []string, defs map[string]typemap.TypeDef, structRules map[string][]zodconfig.StructRule) (map[string]typemap.TypeDef, map[string][]zodconfig.StructRule, []string) {
	var declarations []string
	names := make(map[string]string)
	bind := func(expression string) string {
		if name, ok := names[expression]; ok {
			return name + "()"
		}
		name := "$goCustomPredicate" + strconv.Itoa(len(names))
		names[expression] = name
		declarations = append(declarations, "const "+name+": () => (...args: any[]) => unknown = () => ("+expression+");")
		return name + "()"
	}
	var rules func([]typemap.ValidateRule)
	rules = func(program []typemap.ValidateRule) {
		for i := range program {
			if custom := program[i].Custom; custom != nil && !custom.ServerOnly {
				custom.Predicate = bind(custom.Predicate)
			}
			rules(program[i].Alternatives)
		}
	}
	var definition func(*typemap.TypeDef)
	var field func(*typemap.Field)
	var element func(typemap.Type)
	var refinement func(*typemap.Refinement)
	refinement = func(ref *typemap.Refinement) {
		if ref.ScalarRule != nil {
			rules([]typemap.ValidateRule{*ref.ScalarRule})
		}
		for i := range ref.Alternatives {
			refinement(&ref.Alternatives[i])
		}
	}
	element = func(value typemap.Type) {
		if value == nil {
			return
		}
		info := typemap.Info(value)
		if info.Inline != nil {
			definition(info.Inline)
		}
		element(info.Element)
		element(info.Key)
	}
	field = func(value *typemap.Field) {
		if value.ZodOmit {
			return
		}
		rules(value.Validate)
		rules(value.ElementValidate)
		element(value.Tree)
	}
	definition = func(value *typemap.TypeDef) {
		fields := make(map[string]typemap.Field, len(value.Fields))
		for i := range value.Fields {
			field(&value.Fields[i])
			fields[value.Fields[i].Name] = value.Fields[i]
		}
		if value.Kind == typemap.TypeDefAlias {
			element(value.Alias)
		}
		for i := range value.Refinements {
			if !zodRefinementOmitted(value.Refinements[i], fields) {
				refinement(&value.Refinements[i])
			}
		}
	}
	cloned := make(map[string]typemap.TypeDef, len(defs))
	for name, def := range defs {
		cloned[name] = def
	}
	clonedStructRules := make(map[string][]zodconfig.StructRule, len(structRules))
	for _, name := range order {
		def, exists := defs[name]
		if !exists {
			continue
		}
		def = typemap.ResolveTypeDef(def, nil)
		definition(&def)
		cloned[name] = def
		if values := structRules[name]; len(values) > 0 {
			values = slices.Clone(values)
			for i := range values {
				values[i].Path = slices.Clone(values[i].Path)
				values[i].Predicate = bind(values[i].Predicate)
			}
			clonedStructRules[name] = values
		}
	}
	return cloned, clonedStructRules, declarations
}
