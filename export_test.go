package trpcgo

import "github.com/befabri/trpcgo/internal/codegen"

// TypeTexts returns the types the reflection generator holds as text for
// the procedures of r, with the tree read from each.
func (r *Router) TypeTexts() []codegen.TypeText {
	return codegen.TypeTexts(r.convertProcedures(nil))
}
