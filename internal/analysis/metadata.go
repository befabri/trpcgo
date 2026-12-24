package analysis

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo/internal/typemap"
	"golang.org/x/tools/go/packages"
)

// TypeMetas returns what the source says about the types that pkgs declare and
// about those they import from their own modules, so third-party enum types
// such as time.Duration never leak in as unions. Only the types conversion
// reaches are emitted, because registerUnion and registerAlias run lazily.
func TypeMetas(pkgs []*packages.Package) map[string]typemap.TypeMeta {
	metas := make(map[string]typemap.TypeMeta)
	rootModules := make(map[string]bool)
	rootPkgs := make(map[*packages.Package]bool)
	for _, pkg := range pkgs {
		rootPkgs[pkg] = true
		if pkg.Module != nil && pkg.Module.Path != "" {
			rootModules[pkg.Module.Path] = true
		}
		extractConstGroups(pkg, metas)
		extractTypeInfo(pkg, metas)
	}

	packages.Visit(pkgs, func(pkg *packages.Package) bool {
		if rootPkgs[pkg] {
			return true
		}
		if pkg.Module == nil || pkg.Module.Path == "" || !rootModules[pkg.Module.Path] {
			return false
		}
		extractConstGroups(pkg, metas)
		extractTypeInfo(pkg, metas)
		return true
	}, nil)
	return metas
}

// extractConstGroups appends the TypeScript literal of each constant pkg
// declares to the ConstValues of its named basic type.
func extractConstGroups(pkg *packages.Package, metas map[string]typemap.TypeMeta) {
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.CONST {
				continue
			}
			for _, spec := range genDecl.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					obj := pkg.TypesInfo.Defs[name]
					if obj == nil {
						continue
					}
					c, ok := obj.(*types.Const)
					if !ok {
						continue
					}
					named, ok := c.Type().(*types.Named)
					if !ok {
						continue
					}
					if _, ok := named.Underlying().(*types.Basic); !ok {
						continue
					}
					key := typemap.TypeID(named.Obj())
					meta := metas[key]
					meta.ConstValues = append(meta.ConstValues, constToTSLiteral(c))
					metas[key] = meta
				}
			}
		}
	}
}

// extractTypeInfo scans type declarations for aliases and comments.
func extractTypeInfo(pkg *packages.Package, metas map[string]typemap.TypeMeta) {
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				obj := pkg.TypesInfo.Defs[ts.Name]
				if obj == nil {
					continue
				}
				key := typemap.TypeID(obj)
				meta := metas[key]

				if ts.Assign.IsValid() {
					meta.IsAlias = true
				} else if tn, ok := obj.(*types.TypeName); ok {
					// A defined basic type is an alias unless it has constants,
					// which extractConstGroups must already have recorded.
					if _, isBasic := tn.Type().Underlying().(*types.Basic); isBasic {
						if len(meta.ConstValues) == 0 {
							meta.IsAlias = true
						}
					}
				}

				doc := ts.Doc
				if doc == nil && len(genDecl.Specs) == 1 {
					doc = genDecl.Doc
				}
				if doc != nil {
					meta.Comment = strings.TrimSpace(doc.Text())
				}

				if st, ok := ts.Type.(*ast.StructType); ok && st.Fields != nil {
					fieldComments := make(map[int]string)
					idx := 0
					for _, field := range st.Fields.List {
						n := max(len(field.Names), 1) // embedded fields have no names
						if field.Doc != nil {
							comment := strings.TrimSpace(field.Doc.Text())
							for j := range n {
								fieldComments[idx+j] = comment
							}
						}
						idx += n
					}
					if len(fieldComments) > 0 {
						meta.FieldComments = fieldComments
					}
				}

				metas[key] = meta
			}
		}
	}
}

func constToTSLiteral(c *types.Const) string {
	val := c.Val()
	switch val.Kind() {
	case constant.String:
		return fmt.Sprintf("%q", constant.StringVal(val))
	case constant.Float:
		// ExactString renders fractions as rationals such as 1/2, which is not
		// a TypeScript numeric literal.
		if basic, ok := c.Type().Underlying().(*types.Basic); ok && basic.Kind() == types.Float32 {
			// Float32Val rounds the exact value once; converting through
			// float64 first can double-round near a float32 midpoint.
			f, _ := constant.Float32Val(val)
			return strconv.FormatFloat(float64(f), 'g', -1, 32)
		}
		f, _ := constant.Float64Val(val)
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return val.ExactString()
}
