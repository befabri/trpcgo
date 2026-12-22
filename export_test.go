package trpcgo

import (
	"cmp"
	"go/types"
	"maps"
	"reflect"
	"slices"

	"github.com/befabri/trpcgo/internal/analysis"
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
)

func (r *Router) GeneratedTypes() ([]codegen.ProcEntry, []typemap.TypeDef) {
	return r.convertProcedures(nil)
}

// RenderSource renders the files that the watcher of r writes once it has read
// the registrations from the source. typeOf finds a type of r there.
func (r *Router) RenderSource(metas map[string]typemap.TypeMeta, typeOf func(reflect.Type) (types.Type, error)) (typesTS, zodTS string, err error) {
	opts := r.watchOpts("", nil)
	opts.zodOutput = cmp.Or(opts.zodOutput, "schemas.ts")
	program, err := typemap.CompileValidation(opts.zodValidation)
	if err != nil {
		return "", "", err
	}
	result := &analysis.Result{TypeMetas: metas}
	for _, path := range slices.Sorted(maps.Keys(r.procedures)) {
		registered := r.procedures[path]
		procedure := analysis.Procedure{Path: path, Type: string(registered.typ)}
		if registered.inputType != nil {
			if procedure.InputType, err = typeOf(registered.inputType); err != nil {
				return "", "", err
			}
		}
		if procedure.OutputType, err = typeOf(registered.outputType); err != nil {
			return "", "", err
		}
		result.Procedures = append(result.Procedures, procedure)
	}
	files, err := renderFiles(codegen.Prepare(result, metas, program), program, opts)
	if err != nil {
		return "", "", err
	}
	return files.types.String(), files.zod.String(), nil
}
