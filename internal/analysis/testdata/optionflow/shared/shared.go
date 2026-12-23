// Package shared has the procedure options that its importer registers with.
package shared

import (
	"fmt"

	"github.com/befabri/trpcgo"
)

type User struct {
	ID       string
	Password string
}

type PublicUser struct{ ID string }

type Post struct{ ID string }

type Comment struct{ Text string }

func public(u User) (PublicUser, error) { return PublicUser{ID: u.ID}, nil }

var (
	Viewer                        = trpcgo.Procedure()
	Public                        = trpcgo.Procedure().With(trpcgo.OutputParser(public))
	None   func(any) (any, error) = nil
)

// Text is for handlers whose result implements the interface.
var Text = trpcgo.OutputParser(func(s fmt.Stringer) (string, error) { return s.String(), nil })

// Each base has the option that it was made with.
var (
	plainBase  = base(trpcgo.WithMeta("plain"))
	publicBase = base(trpcgo.OutputParser(public))
)

func base(option trpcgo.ProcedureOption) *trpcgo.ProcedureBuilder { return trpcgo.Procedure(option) }

func PlainBase() *trpcgo.ProcedureBuilder  { return plainBase }
func PublicBase() *trpcgo.ProcedureBuilder { return publicBase }

func Sanitized() trpcgo.ProcedureOption { return trpcgo.OutputParser(public) }

// Checked returns a parser that keeps the type.
func Checked() trpcgo.ProcedureOption {
	return trpcgo.OutputParser(func(p Post) (Post, error) { return p, nil })
}
