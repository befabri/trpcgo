package trpcgo_test

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
)

// renderRouter returns the types and the schemas that the generator writes for
// r. The generator reads source, and a test registers procedures in a running
// program, so each type of r is looked up in the source of the tests, which is
// loaded once. test is the name of the running test.
func renderRouter(test string, r *trpcgo.Router) (typesTS, zodTS string, err error) {
	source, err := loadTestSource()
	if err != nil {
		return "", "", err
	}
	// go/types completes some types when they are first asked for more.
	source.mu.Lock()
	defer source.mu.Unlock()
	test, _, _ = strings.Cut(test, "/")
	return r.RenderSource(source.metas, func(t reflect.Type) (types.Type, error) { return source.find(t, test) })
}

// testSource is what the source of this package's tests says about types.
type testSource struct {
	mu       sync.Mutex
	metas    map[string]typemap.TypeMeta
	packages map[string]*types.Package
	// local holds the types declared inside functions and the instances of
	// generic types, by typemap.InstanceID.
	local map[string][]localType
}

// A localType is visible in the function named in, or everywhere if that is "".
type localType struct {
	typ types.Type
	in  string
}

var loadTestSource = sync.OnceValues(func() (*testSource, error) {
	loaded, err := packages.Load(&packages.Config{Mode: analysis.LoadMode, Tests: true}, ".")
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(loaded, func(pkg *packages.Package) bool { return strings.HasSuffix(pkg.PkgPath, "_test") })
	if at < 0 {
		return nil, fmt.Errorf("no external test package among %v", loaded)
	}
	tests := loaded[at : at+1]
	source := &testSource{metas: analysis.TypeMetas(tests), packages: make(map[string]*types.Package), local: make(map[string][]localType)}
	packages.Visit(tests, nil, func(pkg *packages.Package) {
		source.packages[pkg.PkgPath] = pkg.Types
		if pkg.Module == nil || pkg.Module.Path != tests[0].Module.Path {
			return
		}
		for _, problem := range pkg.Errors {
			err = fmt.Errorf("package %s: %w", pkg.PkgPath, problem)
		}
		source.add(pkg)
	})
	return source, err
})

func (s *testSource) add(pkg *packages.Package) {
	functions := make(map[types.Object]string)
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(function, func(n ast.Node) bool {
				if spec, ok := n.(*ast.TypeSpec); ok && spec.Assign == token.NoPos {
					object := pkg.TypesInfo.Defs[spec.Name]
					functions[object] = function.Name.Name
					s.addType(object.Type(), function.Name.Name)
				}
				return true
			})
		}
	}
	for _, instance := range pkg.TypesInfo.Instances {
		if _, ok := instance.Type.(*types.Named); ok && !typemap.ContainsTypeParameter(instance.Type) {
			s.addType(instance.Type, functionOf(instance.Type, functions))
		}
	}
}

func (s *testSource) addType(t types.Type, in string) {
	id := typemap.InstanceID(t.(*types.Named))
	at := slices.IndexFunc(s.local[id], func(known localType) bool { return types.Identical(known.typ, t) })
	if at < 0 {
		s.local[id] = append(s.local[id], localType{typ: t, in: in})
	} else if known := &s.local[id][at]; types.TypeString(t, nil) < types.TypeString(known.typ, nil) {
		known.typ = t // Aliases of its arguments differ, and the choice must not.
	}
}

// functionOf returns the name of the function that declares t or one of its
// type arguments, or "".
func functionOf(t types.Type, functions map[types.Object]string) string {
	switch t := types.Unalias(t).(type) {
	case *types.Named:
		if in := functions[t.Obj()]; in != "" {
			return in
		}
		for arg := range t.TypeArgs().Types() {
			if in := functionOf(arg, functions); in != "" {
				return in
			}
		}
	case *types.Map:
		return functionOf(t.Key(), functions) + functionOf(t.Elem(), functions)
	case interface{ Elem() types.Type }:
		return functionOf(t.Elem(), functions)
	}
	return ""
}

// find returns the type in the source that t is at run time. test is the
// function that decides between types of one name: reflection does not say in
// which function a type was declared.
func (s *testSource) find(t reflect.Type, test string) (types.Type, error) {
	if t.Name() != "" {
		return s.named(t, test)
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		elem, err := s.find(t.Elem(), test)
		if err != nil {
			return nil, err
		}
		switch t.Kind() {
		case reflect.Pointer:
			return types.NewPointer(elem), nil
		case reflect.Slice:
			return types.NewSlice(elem), nil
		case reflect.Array:
			return types.NewArray(elem, int64(t.Len())), nil
		}
		key, err := s.find(t.Key(), test)
		if err != nil {
			return nil, err
		}
		return types.NewMap(key, elem), nil
	case reflect.Struct:
		var fields []*types.Var
		var tags []string
		for field := range t.Fields() {
			typ, err := s.find(field.Type, test)
			if err != nil {
				return nil, err
			}
			fields = append(fields, types.NewField(token.NoPos, s.packages[field.PkgPath], field.Name, typ, field.Anonymous))
			tags = append(tags, string(field.Tag))
		}
		return types.NewStruct(fields, tags), nil
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return types.Universe.Lookup("any").Type(), nil
		}
	}
	return nil, fmt.Errorf("no way to find %s in the source of the tests: give it a name", t)
}

// localNumber is what the compiler adds to the name of a type declared inside a
// function when it is a type argument.
var localNumber = regexp.MustCompile(`·\d+`)

func (s *testSource) named(t reflect.Type, test string) (types.Type, error) {
	if t.PkgPath() == "" {
		return types.Universe.Lookup(t.Name()).Type(), nil
	}
	name := localNumber.ReplaceAllString(t.Name(), "")
	var visible, elsewhere []types.Type
	add := func(c localType) {
		switch {
		case !sameType(t, c.typ, make(map[reflect.Type]bool)):
		case c.in == "" || c.in == test:
			visible = append(visible, c.typ)
		default:
			elsewhere = append(elsewhere, c.typ)
		}
	}
	if pkg := s.packages[t.PkgPath()]; pkg != nil {
		if object := pkg.Scope().Lookup(name); object != nil {
			add(localType{typ: object.Type()})
		}
	}
	for _, c := range s.local[t.PkgPath()+"."+name] {
		add(c)
	}
	if len(visible) == 0 {
		visible = elsewhere // of a function that registers for the test
	}
	switch len(visible) {
	case 0:
		return nil, fmt.Errorf("the source of the tests has no type %s.%s: write it out in the test", t.PkgPath(), name)
	case 1:
		return visible[0], nil
	}
	return nil, fmt.Errorf("the source of the tests has %d types %s.%s that %s may use: rename one", len(visible), t.PkgPath(), name, test)
}

// sameType reports whether typ is what t is at run time. It looks inside the
// named types of the tests alone, as others have a name of their own. seen
// holds the ones it is inside of.
func sameType(t reflect.Type, typ types.Type, seen map[reflect.Type]bool) bool {
	typ = types.Unalias(typ)
	if named, ok := typ.(*types.Named); ok {
		name, _, _ := strings.Cut(localNumber.ReplaceAllString(t.Name(), ""), "[")
		if pkg := named.Obj().Pkg(); name != named.Obj().Name() || pkg != nil && pkg.Path() != t.PkgPath() {
			return false
		}
		if seen[t] || !strings.HasSuffix(t.PkgPath(), "_test") {
			return true
		}
		seen[t] = true
		typ = named.Underlying()
	} else if t.PkgPath() != "" {
		return false
	}
	switch typ := typ.(type) {
	case *types.Basic:
		return t.Kind().String() == types.Typ[typ.Kind()].Name()
	case *types.Pointer:
		return t.Kind() == reflect.Pointer && sameType(t.Elem(), typ.Elem(), seen)
	case *types.Slice:
		return t.Kind() == reflect.Slice && sameType(t.Elem(), typ.Elem(), seen)
	case *types.Array:
		return t.Kind() == reflect.Array && int64(t.Len()) == typ.Len() && sameType(t.Elem(), typ.Elem(), seen)
	case *types.Map:
		return t.Kind() == reflect.Map && sameType(t.Key(), typ.Key(), seen) && sameType(t.Elem(), typ.Elem(), seen)
	case *types.Chan:
		return t.Kind() == reflect.Chan && sameType(t.Elem(), typ.Elem(), seen)
	case *types.Interface:
		return t.Kind() == reflect.Interface
	case *types.Signature:
		return t.Kind() == reflect.Func
	case *types.Struct:
		if t.Kind() != reflect.Struct || typ.NumFields() != t.NumField() {
			return false
		}
		for i := range typ.NumFields() {
			field := t.Field(i)
			if field.Name != typ.Field(i).Name() || string(field.Tag) != typ.Tag(i) || !sameType(field.Type, typ.Field(i).Type(), seen) {
				return false
			}
		}
		return true
	}
	return false
}

// registerElsewhere registers a type that shares its name with one of the test.
func registerElsewhere(r *trpcgo.Router) {
	type Twin struct {
		Elsewhere bool `json:"elsewhere"`
	}
	trpcgo.MustVoidQuery(r, "twin", func(context.Context) (Twin, error) { return Twin{}, nil })
}

// registerSameFields registers a type that differs from one of the test in the
// type of a field alone.
func registerSameFields(r *trpcgo.Router) {
	type Twin struct {
		Here []string `json:"here"`
	}
	trpcgo.MustVoidQuery(r, "twin", func(context.Context) (Twin, error) { return Twin{}, nil })
}

func registerComposed[T any](r *trpcgo.Router) {
	trpcgo.MustVoidQuery(r, "composed", func(context.Context) (map[string][]*T, error) { return nil, nil })
	trpcgo.MustVoidQuery(r, "instance", func(context.Context) (GenPair[[]T, T], error) { return GenPair[[]T, T]{}, nil })
}

// The tests of the generator rely on renderRouter to take the type that a test
// registers, or to say that it cannot.
func TestRenderRouterFindsTypes(t *testing.T) {
	type Twin struct {
		Here int `json:"here"`
	}
	for _, tc := range []struct {
		name     string
		register func(*trpcgo.Router)
		want     string // in the types, or in the error
		fails    bool
	}{
		{"declared in the test", func(r *trpcgo.Router) {
			trpcgo.MustVoidQuery(r, "twin", func(context.Context) (Twin, error) { return Twin{}, nil })
		}, "export interface Twin {\n  here: number;\n}", false},
		{"declared in another function", registerElsewhere, "export interface Twin {\n  elsewhere: boolean;\n}", false},
		{"with the fields of one of the test", registerSameFields, "export interface Twin {\n  here: string[];\n}", false},
		{"type argument declared in the test", func(r *trpcgo.Router) {
			trpcgo.MustVoidQuery(r, "page", func(context.Context) (GenPage[Twin], error) { return GenPage[Twin]{}, nil })
		}, "page: $Query<void, GenPage<Twin>>;", false},
		{"without a name", func(r *trpcgo.Router) {
			trpcgo.MustVoidQuery(r, "fields", func(context.Context) (map[int8][2]struct {
				GenAlpha
				hidden string
				Any    any `json:"any"`
			}, error) {
				return nil, nil
			})
		}, "fields: $Query<void, Record<number, { id: string; name: string; any: unknown }[]>>;", false},
		{"composed in a generic function", func(r *trpcgo.Router) {
			trpcgo.MustVoidQuery(r, "pair", func(context.Context) (GenPair[[]GenBeta, GenBeta], error) {
				return GenPair[[]GenBeta, GenBeta]{}, nil
			})
			registerComposed[GenBeta](r)
		}, "composed: $Query<void, Record<string, (GenBeta | null)[]>>;", false},
		{"instance that no source writes", registerComposed[GenGamma], "has no type github.com/befabri/trpcgo_test.GenPair[[]github.com/befabri/trpcgo_test.GenGamma,github.com/befabri/trpcgo_test.GenGamma]", true},
		{"one name for two types", func(r *trpcgo.Router) {
			{
				type Same struct{ V string }
				_ = Same{}
			}
			type Same struct{ V string }
			trpcgo.MustVoidQuery(r, "same", func(context.Context) (Same, error) { return Same{}, nil })
		}, "has 2 types github.com/befabri/trpcgo_test.Same that TestRenderRouterFindsTypes may use: rename one", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := trpcgo.NewRouter()
			t.Cleanup(func() { _ = r.Close() })
			tc.register(r)
			types, _, err := renderRouter(t.Name(), r)
			if tc.fails != (err != nil) {
				t.Fatalf("error = %v, want one: %t", err, tc.fails)
			}
			if err != nil {
				types = err.Error()
			}
			if !strings.Contains(types, tc.want) {
				t.Errorf("missing %q:\n%s", tc.want, types)
			}
		})
	}
}
