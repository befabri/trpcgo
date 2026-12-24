package codegen

import (
	"bytes"

	"github.com/befabri/trpcgo/internal/typemap"
)

// Output names one of the files that a generation writes.
type Output string

const (
	Types      Output = "types"
	ZodSchemas Output = "zod schemas"
	EnumValues Output = "enum values"
)

// RenderError is why [Render] cannot render Output.
type RenderError struct {
	Output Output
	Err    error
}

func (e *RenderError) Error() string { return string(e.Output) + ": " + e.Err.Error() }

func (e *RenderError) Unwrap() error { return e.Err }

// RenderOptions says what [Render] renders besides the procedures.
type RenderOptions struct {
	ExportedTypes bool // whether the source was read for its exported types as well
	Zod           bool // whether to render schemas
	ZodMini       bool
	// AllowUnknownFields and Validation are those of [ZodOptions].
	AllowUnknownFields bool
	Validation         *typemap.ValidationProgram
	Enums              bool // whether to render enum values
}

// Render renders every file of a generation, before any is written. One that is
// not asked for is empty, and so are schemas that no input needs.
func Render(gen *GenerateResult, opts RenderOptions) (map[Output][]byte, error) {
	var types, zod, enums bytes.Buffer
	var err error
	if opts.ExportedTypes && len(gen.Procs) == 0 {
		// A package without procedures may be used where @trpc/server is not
		// installed.
		err = WriteTypes(&types, gen.Defs)
	} else {
		err = WriteAppRouter(&types, gen.Procs, gen.Defs)
	}
	if err != nil {
		return nil, &RenderError{Types, err}
	}
	if opts.Zod {
		style := typemap.ZodStandard
		if opts.ZodMini {
			style = typemap.ZodMini
		}
		if err := WriteZodSchemas(&zod, gen.Procs, gen.Defs, style, ZodOptions{AllowUnknownFields: opts.AllowUnknownFields, Validation: opts.Validation, Roots: gen.Roots}); err != nil {
			return nil, &RenderError{ZodSchemas, err}
		}
	}
	if opts.Enums {
		if err := WriteEnums(&enums, gen.Defs); err != nil {
			return nil, &RenderError{EnumValues, err}
		}
	}
	return map[Output][]byte{Types: types.Bytes(), ZodSchemas: zod.Bytes(), EnumValues: enums.Bytes()}, nil
}
