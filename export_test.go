package trpcgo

import (
	"github.com/befabri/trpcgo/internal/codegen"
	"github.com/befabri/trpcgo/internal/typemap"
)

func (r *Router) GeneratedTypes() ([]codegen.ProcEntry, []typemap.TypeDef) {
	return r.convertProcedures(nil)
}
