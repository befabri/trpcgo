package judge

// Gap is something the generators are known to get wrong. Random types leave
// it out while it is in Open, so that they still find what
// nobody knows about. A type in the package inputs shows each one.
type Gap string

const (
	ShadowedRules Gap = "rules on a field that another one hides"
	PointerBases  Gap = "a base reached through an embedded pointer"
	AliasElements Gap = "a list of an alias of a struct"
)

// Open are the gaps that are not fixed yet, with their numbers in the list of
// known issues.
var Open = map[Gap]int{
	PointerBases:  37,
	ShadowedRules: 38, AliasElements: 42,
}
