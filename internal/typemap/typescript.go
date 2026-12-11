package typemap

import "strings"

// propertyDeclaration returns the declaration of f as a property of type ts.
func propertyDeclaration(f Field, ts string) string {
	var b strings.Builder
	if f.Readonly {
		b.WriteString("readonly ")
	}
	b.WriteString(QuotePropName(f.Name))
	if f.Optional {
		b.WriteByte('?')
	}
	b.WriteString(": ")
	b.WriteString(ts)
	return b.String()
}
