package judge

// Gap is something the generators are known to get wrong. Random types and
// their values leave it out while it is in Open, so that they still find what
// nobody knows about. A type in the package inputs shows each one.
type Gap string

const (
	NilElements    Gap = "nil pointers in lists and maps"
	BigIntegers    Gap = "64-bit integers at the end of their range"
	ProtoKeys      Gap = "a map key named __proto__"
	RequiredAny    Gap = "required on any and json.RawMessage"
	OmittedStructs Gap = "a missing or omitted struct whose zero value breaks its rules"
	ShadowedRules  Gap = "rules on a field that another one hides"
	PointerBases   Gap = "a base reached through an embedded pointer"
	AliasElements  Gap = "a list of an alias of a struct"
	ComparedZero   Gap = "eq and ne on an optional number"
)

// Open are the gaps that are not fixed yet, with their numbers in the list of
// known issues.
var Open = map[Gap]int{
	NilElements: 22, BigIntegers: 27, ProtoKeys: 5, RequiredAny: 3, OmittedStructs: 40, PointerBases: 37,
	ShadowedRules: 38, ComparedZero: 39,
	AliasElements: 42,
}

// leaveOut is Open in a program of random types, and empty otherwise.
var leaveOut map[Gap]int

func leftOut(g Gap) bool {
	_, ok := leaveOut[g]
	return ok
}
