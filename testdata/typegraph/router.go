package typegraph

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/befabri/trpcgo"
)

var registrations = map[string]func(*trpcgo.Router){}

func define[T any]() {
	name := reflect.TypeFor[T]().Name()
	registrations[name] = func(r *trpcgo.Router) {
		//trpcgo:skip
		trpcgo.MustQuery(r, name, func(context.Context, T) (string, error) { return "", nil })
	}
}

func init() {
	define[RecursiveInput]()
	define[RecursiveMap]()
	define[RecursiveSlice]()
	define[GenericInput]()
	define[GenericInlineRecursiveInput]()
	define[GenericExtendedInput]()
	define[OmittedPacketInput]()
	define[OmittedInheritanceInput]()
	define[GenericMapInput]()
	define[RequiredOmitInput]()
	define[InlineInput]()
	define[QuotedPointerInput]()
	define[IntegerMapInput]()
	define[AnonymousMenu]()
	define[AnonymousRecursionInput]()
}

// Names returns the name of every fixture Register knows.
func Names() []string { return slices.Sorted(maps.Keys(registrations)) }

// Register exposes the named fixtures through the public router API so
// reflection sees the procedure inputs the static mapper reads from types.go.
// An unknown name panics rather than letting a test silently skip a fixture.
func Register(r *trpcgo.Router, names ...string) {
	for _, name := range names {
		register, ok := registrations[name]
		if !ok {
			panic("unregistered type graph fixture: " + name)
		}
		register(r)
	}
}
